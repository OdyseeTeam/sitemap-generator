package main

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode"

	"odysee-sitemap-generator/chainquery"
	"odysee-sitemap-generator/configs"

	"github.com/ikeikeikeike/go-sitemap-generator/stm"
	"github.com/lbryio/lbry.go/v2/extras/null"
	"github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
)

var (
	playerEndpoint        string
	embedEndpoint         string
	website               string
	sitemapEndpoint       string
	sitemapType           string
	sitemapPathPrefix     string
	requireCanonicalURL   bool
	includeContentLoc     bool
	excludeMature         bool
	excludeMatureText     bool
	excludeRestricted     bool
	thumbnailPolicy       string
	thumbnailCheckTimeout time.Duration
	trustedThumbnailHosts string
	pingSearchEngines     bool
	printClaimColumns     bool
)
var cqApi *chainquery.CQApi

var matureTags = map[string]bool{
	"porn": true, "porno": true, "nsfw": true, "mature": true, "xxx": true,
	"sex": true, "creampie": true, "blowjob": true, "handjob": true,
	"boobs": true, "big boobs": true, "big dick": true, "pussy": true,
	"cumshot": true, "anal": true, "hard fucking": true, "ass": true,
	"fuck": true, "hentai": true,
}

var restrictedTags = map[string]bool{
	"c:unlisted": true, "c:private": true,
	"c:members-only": true, "chat:members-only": true,
	"c:purchase": true, "c:rental": true,
}

var claimIDPattern = regexp.MustCompile(`[0-9a-fA-F]{1,64}`)

const invalidURLLogLimit = 160

const (
	thumbnailPolicyAll           = "all"
	thumbnailPolicyTrusted       = "trusted"
	thumbnailPolicyProbeExternal = "probe-external"
)

var trustedThumbnailHostSet = map[string]bool{}
var thumbnailReachabilityCache = map[string]bool{}
var thumbnailProbe = probeThumbnail

type processStats struct {
	Added                int
	InvalidThumbnail     int
	UntrustedThumbnail   int
	UnreachableThumbnail int
	MissingSdHash        int
	PolicySkipped        int
	MissingCanonical     int
}

func (s *processStats) Add(other processStats) {
	s.Added += other.Added
	s.InvalidThumbnail += other.InvalidThumbnail
	s.UntrustedThumbnail += other.UntrustedThumbnail
	s.UnreachableThumbnail += other.UnreachableThumbnail
	s.MissingSdHash += other.MissingSdHash
	s.PolicySkipped += other.PolicySkipped
	s.MissingCanonical += other.MissingCanonical
}

func (s processStats) Skipped() int {
	return s.InvalidThumbnail + s.UntrustedThumbnail + s.UnreachableThumbnail + s.MissingSdHash + s.PolicySkipped + s.MissingCanonical
}

func main() {
	cmd := &cobra.Command{
		Use:   "sitemap-generator",
		Short: "builds and uploads a sitemap for odysee.com",
		Run:   crawler,
		Args:  cobra.RangeArgs(0, 0),
	}

	cmd.Flags().StringVar(&playerEndpoint, "player-endpoint", "https://player.odycdn.com/", "endpoint of the player")
	cmd.Flags().StringVar(&embedEndpoint, "embed-endpoint", "https://odysee.com/$/embed/", "endpoint for embeds")
	cmd.Flags().StringVar(&website, "website", "https://odysee.com", "endpoint for embeds")
	cmd.Flags().StringVar(&sitemapEndpoint, "sitemap-endpoint", "https://sitemaps.odysee.com", "endpoint for embeds")
	cmd.Flags().StringVar(&sitemapType, "type", "global", "type of sitemap to generate (global, monthly, weekly, daily, hourly")
	cmd.Flags().StringVar(&sitemapPathPrefix, "sitemap-path-prefix", "", "optional path prefix under the public sitemap root")
	cmd.Flags().BoolVar(&requireCanonicalURL, "require-canonical-url", true, "skip claims that cannot be converted to a canonical-style watch URL")
	cmd.Flags().BoolVar(&includeContentLoc, "include-content-loc", false, "include direct video content_loc URLs")
	cmd.Flags().BoolVar(&excludeMature, "exclude-mature", true, "skip mature/NSFW claims")
	cmd.Flags().BoolVar(&excludeMatureText, "exclude-mature-text", true, "also skip mature claims by exact title/name/description terms")
	cmd.Flags().BoolVar(&excludeRestricted, "exclude-restricted", true, "skip unlisted, private, members-only, and paywalled claims")
	cmd.Flags().StringVar(&thumbnailPolicy, "thumbnail-policy", thumbnailPolicyTrusted, "thumbnail handling: all, trusted, probe-external")
	cmd.Flags().DurationVar(&thumbnailCheckTimeout, "thumbnail-check-timeout", 2*time.Second, "timeout for external thumbnail probes")
	cmd.Flags().StringVar(&trustedThumbnailHosts, "trusted-thumbnail-hosts", "thumbnails.lbry.com,thumbnails.odycdn.com,thumbs.odycdn.com,cards.odycdn.com", "comma-separated thumbnail hosts accepted without probing")
	cmd.Flags().BoolVar(&pingSearchEngines, "ping-search-engines", false, "ping search engines after generating sitemaps")
	cmd.Flags().BoolVar(&printClaimColumns, "print-claim-columns", false, "print Chainquery claim table columns and exit")

	if err := cmd.Execute(); err != nil {
		fmt.Println(err)
		os.Exit(1)
	}
}
func crawler(cmd *cobra.Command, args []string) {
	err := configs.Init("./config.json")
	if err != nil {
		panic(err)
	}
	cqApi, err = chainquery.Init()
	if err != nil {
		panic(err)
	}
	if printClaimColumns {
		for _, column := range cqApi.ClaimColumns() {
			fmt.Println(column)
		}
		return
	}
	logrus.Infof(
		"optional claim columns: canonical_url=%t short_url=%t tags=%t claim_id_list=%t",
		cqApi.HasClaimColumn("canonical_url"),
		cqApi.HasClaimColumn("short_url"),
		cqApi.HasClaimColumn("tags"),
		cqApi.HasClaimColumn("claim_id_list"),
	)
	if requireCanonicalURL && !cqApi.HasClaimColumn("canonical_url") && !cqApi.HasClaimColumn("short_url") {
		logrus.Info("Chainquery has no canonical_url or short_url column; deriving root watch URLs from name/claim_id fields")
	}
	initThumbnailPolicy()

	prevId := uint64(0)
	sm := stm.NewSitemap()
	sm.SetSitemapsPath(getSitemapPath())
	sm.SetDefaultHost(website)
	sm.SetSitemapsHost(sitemapEndpoint)
	sm.SetCompress(true)
	sm.Create()

	topId, err := cqApi.GetTopID()
	if err != nil {
		panic(err)
	}

	since := time.Time{}

	switch sitemapType {
	case "global":
	case "monthly":
		since = time.Now().AddDate(0, -1, 0)
	case "weekly":
		since = time.Now().AddDate(0, 0, -7)
	case "daily":
		since = time.Now().AddDate(0, 0, -1)
	case "hourly":
		since = time.Now().Add(-1 * time.Hour)
	default:
		panic("invalid sitemap type")
	}

	if sitemapType != "global" {
		startId, err := cqApi.GetIdFor(since)
		if err != nil {
			panic(err)
		}
		if startId == 0 {
			logrus.Infof("no claims found for %s sitemap window", sitemapType)
			finalizeSitemap(sm)
			return
		}
		prevId = startId - 1
	}

	totalStats := processStats{}

	for prevId < topId {
		var claims []*chainquery.Claim
		var nextId uint64
		claims, nextId, err = cqApi.GetVideoStreamsBatch(prevId, 50000, since)
		if err != nil {
			panic(err)
		}
		if nextId <= prevId {
			logrus.Warnf("stopping sitemap generation because batch did not advance past id %d", prevId)
			break
		}
		totalStats.Add(processClaims(sm, claims))
		prevId = nextId
	}
	logProcessStats(totalStats)
	if totalStats.Added == 0 {
		logrus.Warn("no sitemap URLs generated; skipping finalization because the sitemap library panics on an empty set")
		return
	}
	finalizeSitemap(sm)
}

func processClaims(sm *stm.Sitemap, claims []*chainquery.Claim) processStats {
	stats := processStats{}
	for _, c := range claims {
		thumbnailURL, skipReason := sitemapThumbnailURL(c.ThumbnailURL)
		switch skipReason {
		case thumbnailSkipInvalid:
			logrus.Errorf("invalid thumbnail URL found: %s", logSafeValue(c.ThumbnailURL))
			stats.InvalidThumbnail++
			continue
		case thumbnailSkipUntrusted:
			stats.UntrustedThumbnail++
			continue
		case thumbnailSkipUnreachable:
			logrus.Warnf("unreachable thumbnail URL found: %s", logSafeValue(c.ThumbnailURL))
			stats.UnreachableThumbnail++
			continue
		}
		if len(c.SdHash) < 10 {
			stats.MissingSdHash++
			continue
		}
		if shouldSkipClaim(c) {
			stats.PolicySkipped++
			continue
		}
		webPath, ok := claimWebPath(c)
		if !ok {
			stats.MissingCanonical++
			continue
		}
		description := parseDescription(c.Description.String, c.Title)
		releaseTime := time.Unix(c.TransactionTime, 0)
		if !c.ReleaseTime.IsNull() {
			releaseTime = time.Unix(c.ReleaseTime.Int64, 0)
		}
		videoURL := stm.URL{
			"thumbnail_loc":    thumbnailURL,
			"title":            c.Title,
			"description":      description,
			"publication_date": releaseTime.Format("2006-01-02T15:04:05-07:00"),
			"player_loc":       stm.Attrs{buildEmbedURL(webPath), map[string]string{"allow_embed": "Yes", "autoplay": "autoplay=1"}},
			"family_friendly":  "yes",
		}
		if includeContentLoc {
			if contentURL := buildContentURL(c); contentURL != "" {
				videoURL["content_loc"] = contentURL
			}
		}
		if !c.Duration.IsNull() && c.Duration.Int >= 1 && c.Duration.Int < 28800 {
			videoURL["duration"] = c.Duration.Int
		}
		urlToAdd := stm.URL{
			"loc":   webPath,
			"video": videoURL,
		}
		sm.Add(urlToAdd)
		stats.Added++
	}
	return stats
}

func logProcessStats(stats processStats) {
	logrus.Infof(
		"generated %d sitemap URLs, skipped %d claims (invalid_thumbnail=%d untrusted_thumbnail=%d unreachable_thumbnail=%d missing_sd_hash=%d policy=%d missing_canonical=%d)",
		stats.Added,
		stats.Skipped(),
		stats.InvalidThumbnail,
		stats.UntrustedThumbnail,
		stats.UnreachableThumbnail,
		stats.MissingSdHash,
		stats.PolicySkipped,
		stats.MissingCanonical,
	)
}

func finalizeSitemap(sm *stm.Sitemap) {
	finalized := sm.Finalize()
	if pingSearchEngines {
		finalized.PingSearchEngines()
	}
}

func getSitemapPath() string {
	prefix := strings.Trim(sitemapPathPrefix, "/")
	if prefix == "" {
		return sitemapType
	}
	return prefix + "/" + sitemapType
}

func initThumbnailPolicy() {
	thumbnailPolicy = strings.ToLower(strings.TrimSpace(thumbnailPolicy))
	switch thumbnailPolicy {
	case thumbnailPolicyAll, thumbnailPolicyTrusted, thumbnailPolicyProbeExternal:
	default:
		panic(fmt.Sprintf("invalid thumbnail policy %q", thumbnailPolicy))
	}
	trustedThumbnailHostSet = parseTrustedThumbnailHosts(trustedThumbnailHosts)
	thumbnailReachabilityCache = map[string]bool{}
	logrus.Infof("thumbnail policy: %s, trusted_hosts=%s", thumbnailPolicy, trustedThumbnailHosts)
}

func parseTrustedThumbnailHosts(raw string) map[string]bool {
	hosts := map[string]bool{}
	for _, host := range strings.Split(raw, ",") {
		host = normalizeHost(host)
		if host != "" {
			hosts[host] = true
		}
	}
	return hosts
}

func shouldSkipClaim(c *chainquery.Claim) bool {
	tags := claimTags(c)
	if excludeRestricted && hasBlockedTag(tags, restrictedTags) {
		return true
	}
	if excludeMature && hasBlockedTag(tags, matureTags) {
		return true
	}
	if excludeMature && excludeMatureText && claimTextLooksMature(c) {
		return true
	}
	return false
}

func hasBlockedTag(tags []string, blocked map[string]bool) bool {
	for _, tag := range tags {
		if blocked[tag] {
			return true
		}
	}
	return false
}

func claimTags(c *chainquery.Claim) []string {
	return parseTags(c.Tags.String)
}

func parseTags(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	var stringTags []string
	if err := json.Unmarshal([]byte(raw), &stringTags); err == nil {
		return normalizeTags(stringTags)
	}

	var objectTags []struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal([]byte(raw), &objectTags); err == nil {
		tags := make([]string, 0, len(objectTags))
		for _, tag := range objectTags {
			if tag.Name != "" {
				tags = append(tags, tag.Name)
			} else if tag.Value != "" {
				tags = append(tags, tag.Value)
			}
		}
		return normalizeTags(tags)
	}

	return normalizeTags(strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';'
	}))
}

func normalizeTags(tags []string) []string {
	normalized := make([]string, 0, len(tags))
	for _, tag := range tags {
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag != "" {
			normalized = append(normalized, tag)
		}
	}
	return normalized
}

func claimTextLooksMature(c *chainquery.Claim) bool {
	text := strings.ToLower(strings.Join([]string{c.Name, c.Title, c.Description.String}, " "))
	for tag := range matureTags {
		if containsTerm(text, tag) {
			return true
		}
	}
	return false
}

func containsTerm(text string, term string) bool {
	term = strings.ToLower(strings.TrimSpace(term))
	if term == "" {
		return false
	}
	if strings.Contains(term, " ") {
		return strings.Contains(text, term)
	}
	for _, token := range strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r)
	}) {
		if token == term {
			return true
		}
	}
	return false
}

func claimWebPath(c *chainquery.Claim) (string, bool) {
	for _, candidate := range []string{c.CanonicalURL.String, c.ShortURL.String} {
		if webPath, ok := lbryURIToWebPath(candidate); ok {
			return webPath, true
		}
	}
	if webPath, ok := chainqueryWebPath(c); ok {
		return webPath, true
	}
	if requireCanonicalURL {
		return "", false
	}
	return "/" + escapeWebPathSegment(c.Name) + "/" + escapeWebPathSegment(c.ClaimID), true
}

func chainqueryWebPath(c *chainquery.Claim) (string, bool) {
	if strings.TrimSpace(c.Name) == "" || strings.TrimSpace(c.ClaimID) == "" {
		return "", false
	}

	// Chainquery on the sitemap host does not expose the SDK's is_channel_signature_valid flag.
	// Only use channel-qualified paths when they come from canonical_url/short_url; derived
	// fallback paths stay root-scoped so invalid historical channel signatures still resolve.
	streamShortID := shortClaimID(c.ClaimID, c.ClaimIDList.String, c.ClaimCount)
	streamSegment := escapeWebPathSegment(c.Name + ":" + streamShortID)
	return "/" + streamSegment, true
}

func shortClaimID(claimID string, claimIDList string, claimCount null.Int) string {
	claimID = strings.ToLower(strings.TrimSpace(claimID))
	if claimID == "" {
		return ""
	}

	claimIDs := parseClaimIDList(claimIDList)
	if len(claimIDs) == 0 && !claimCount.IsNull() && claimCount.Int > 1 {
		return claimID
	}

	for prefixLength := 1; prefixLength <= len(claimID); prefixLength++ {
		prefix := claimID[:prefixLength]
		if claimIDPrefixIsUnique(prefix, claimID, claimIDs) {
			return prefix
		}
	}

	return claimID
}

func claimIDPrefixIsUnique(prefix string, currentClaimID string, claimIDs []string) bool {
	for _, claimID := range claimIDs {
		claimID = strings.ToLower(strings.TrimSpace(claimID))
		if claimID == "" || claimID == currentClaimID {
			continue
		}
		if strings.HasPrefix(claimID, prefix) {
			return false
		}
	}
	return true
}

func parseClaimIDList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err == nil {
		return normalizeClaimIDs(ids)
	}

	return normalizeClaimIDs(claimIDPattern.FindAllString(raw, -1))
}

func normalizeClaimIDs(ids []string) []string {
	normalized := make([]string, 0, len(ids))
	seen := make(map[string]bool)
	for _, id := range ids {
		id = strings.ToLower(strings.TrimSpace(id))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		normalized = append(normalized, id)
	}
	return normalized
}

func lbryURIToWebPath(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	raw = strings.TrimPrefix(raw, "lbry://")
	raw = strings.ReplaceAll(raw, "#", ":")
	raw = strings.Trim(raw, "/")
	if raw == "" {
		return "", false
	}
	return "/" + escapeWebPath(raw), true
}

func escapeWebPath(raw string) string {
	segments := strings.Split(raw, "/")
	for i, segment := range segments {
		segments[i] = escapeWebPathSegment(segment)
	}
	return strings.Join(segments, "/")
}

func escapeWebPathSegment(segment string) string {
	escaped := url.PathEscape(segment)
	escaped = strings.ReplaceAll(escaped, "%40", "@")
	escaped = strings.ReplaceAll(escaped, "%3A", ":")
	return strings.ReplaceAll(escaped, "%3a", ":")
}

func buildEmbedURL(webPath string) string {
	return strings.TrimRight(embedEndpoint, "/") + webPath
}

func buildContentURL(c *chainquery.Claim) string {
	if len(c.SdHash) < 6 {
		return ""
	}
	fileName := c.SdHash[:6] + mediaExtension(c.ContentType.String)
	return joinURLPath(playerEndpoint, "api", "v3", "streams", "free", c.Name, c.ClaimID, fileName)
}

func joinURLPath(base string, segments ...string) string {
	escapedSegments := make([]string, 0, len(segments))
	for _, segment := range segments {
		escapedSegments = append(escapedSegments, url.PathEscape(segment))
	}
	return strings.TrimRight(base, "/") + "/" + strings.Join(escapedSegments, "/")
}

func mediaExtension(contentType string) string {
	contentType = strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch contentType {
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	case "video/ogg":
		return ".ogv"
	case "video/x-matroska":
		return ".mkv"
	case "video/quicktime":
		return ".mov"
	}
	if contentType == "" {
		return ""
	}
	extensions, err := mime.ExtensionsByType(contentType)
	if err != nil || len(extensions) == 0 {
		return ""
	}
	return extensions[0]
}

func isHTTPURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

func normalizeHTTPURL(raw string) (string, bool) {
	normalized := strings.TrimSpace(raw)
	if !isHTTPURL(normalized) {
		return "", false
	}
	return normalized, true
}

type thumbnailSkipReason int

const (
	thumbnailSkipNone thumbnailSkipReason = iota
	thumbnailSkipInvalid
	thumbnailSkipUntrusted
	thumbnailSkipUnreachable
)

func sitemapThumbnailURL(raw string) (string, thumbnailSkipReason) {
	thumbnailURL, ok := normalizeHTTPURL(raw)
	if !ok {
		return "", thumbnailSkipInvalid
	}

	switch thumbnailPolicy {
	case thumbnailPolicyAll:
		return thumbnailURL, thumbnailSkipNone
	case thumbnailPolicyTrusted:
		if trustedThumbnailURL(thumbnailURL) {
			return thumbnailURL, thumbnailSkipNone
		}
		return "", thumbnailSkipUntrusted
	case thumbnailPolicyProbeExternal:
		if trustedThumbnailURL(thumbnailURL) || thumbnailReachable(thumbnailURL) {
			return thumbnailURL, thumbnailSkipNone
		}
		return "", thumbnailSkipUnreachable
	default:
		return "", thumbnailSkipInvalid
	}
}

func trustedThumbnailURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return trustedThumbnailHostSet[normalizeHost(parsed.Host)]
}

func normalizeHost(raw string) string {
	host := strings.ToLower(strings.TrimSpace(raw))
	if host == "" {
		return ""
	}
	if splitHost, _, err := net.SplitHostPort(host); err == nil {
		host = splitHost
	}
	return strings.Trim(host, "[]")
}

func thumbnailReachable(thumbnailURL string) bool {
	if reachable, ok := thumbnailReachabilityCache[thumbnailURL]; ok {
		return reachable
	}
	reachable := thumbnailProbe(thumbnailURL)
	thumbnailReachabilityCache[thumbnailURL] = reachable
	return reachable
}

func probeThumbnail(thumbnailURL string) bool {
	client := &http.Client{Timeout: thumbnailCheckTimeout}
	if thumbnailHEADLooksReachable(client, thumbnailURL) {
		return true
	}
	return thumbnailGETLooksReachable(client, thumbnailURL)
}

func thumbnailHEADLooksReachable(client *http.Client, thumbnailURL string) bool {
	req, err := http.NewRequest(http.MethodHead, thumbnailURL, nil)
	if err != nil {
		return false
	}
	setThumbnailProbeHeaders(req)
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return false
	}
	return contentTypeLooksImage(resp.Header.Get("Content-Type"))
}

func thumbnailGETLooksReachable(client *http.Client, thumbnailURL string) bool {
	req, err := http.NewRequest(http.MethodGet, thumbnailURL, nil)
	if err != nil {
		return false
	}
	setThumbnailProbeHeaders(req)
	req.Header.Set("Range", "bytes=0-511")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return false
	}
	if contentTypeLooksImage(resp.Header.Get("Content-Type")) {
		return true
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512))
	if err != nil || len(body) == 0 {
		return false
	}
	return contentTypeLooksImage(http.DetectContentType(body))
}

func setThumbnailProbeHeaders(req *http.Request) {
	req.Header.Set("User-Agent", "Odysee-Sitemap-Generator/2026")
	req.Header.Set("Accept", "image/*,*/*;q=0.8")
}

func contentTypeLooksImage(contentType string) bool {
	contentType = strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	return strings.HasPrefix(contentType, "image/")
}

func logSafeValue(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return "<empty>"
	}
	cleaned = strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', '\t':
			return ' '
		default:
			return r
		}
	}, cleaned)
	runes := []rune(cleaned)
	if len(runes) > invalidURLLogLimit {
		return string(runes[:invalidURLLogLimit]) + "..."
	}
	return cleaned
}

func parseDescription(description string, title string) string {
	description = strings.TrimSpace(description)
	if description == "" {
		description = fmt.Sprintf("View %s on Odysee", title)
	}
	runes := []rune(description)
	if len(runes) > 2048 {
		return string(runes[:2048]) + "..."
	}
	return description
}
