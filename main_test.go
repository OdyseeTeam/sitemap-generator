package main

import (
	"strings"
	"testing"

	"odysee-sitemap-generator/chainquery"

	"github.com/lbryio/lbry.go/v2/extras/null"
)

func TestLbryURIToWebPath(t *testing.T) {
	got, ok := lbryURIToWebPath("lbry://@Painmore#2/basterd-bitch#b")
	if !ok {
		t.Fatal("expected canonical URI to convert")
	}
	want := "/@Painmore:2/basterd-bitch:b"
	if got != want {
		t.Fatalf("unexpected web path: got %q, want %q", got, want)
	}
}

func TestLbryURIToWebPathEscapesSegments(t *testing.T) {
	got, ok := lbryURIToWebPath("lbry://@Script_examples#1/Chômage, reconversion#7")
	if !ok {
		t.Fatal("expected canonical URI to convert")
	}
	want := "/@Script_examples:1/Ch%C3%B4mage%2C%20reconversion:7"
	if got != want {
		t.Fatalf("unexpected escaped web path: got %q, want %q", got, want)
	}
}

func TestClaimWebPathRequiresCanonicalURL(t *testing.T) {
	requireCanonicalURL = true
	t.Cleanup(func() { requireCanonicalURL = true })

	_, ok := claimWebPath(&chainquery.Claim{Name: "video"})
	if ok {
		t.Fatal("expected claim without canonical URL or claim ID to be skipped")
	}
}

func TestClaimWebPathDerivesUnchannelledPath(t *testing.T) {
	requireCanonicalURL = true
	t.Cleanup(func() { requireCanonicalURL = true })

	got, ok := claimWebPath(&chainquery.Claim{
		Name:       "video name",
		ClaimID:    strings.Repeat("a", 40),
		ClaimCount: null.IntFrom(1),
	})
	if !ok {
		t.Fatal("expected derived URL")
	}
	want := "/video%20name:a"
	if got != want {
		t.Fatalf("unexpected derived path: got %q, want %q", got, want)
	}
}

func TestClaimWebPathDerivesRootPathWithPublisherData(t *testing.T) {
	requireCanonicalURL = true
	t.Cleanup(func() { requireCanonicalURL = true })

	got, ok := claimWebPath(&chainquery.Claim{
		Name:        "basterd-bitch",
		ClaimID:     "b266be0af7aa77a802e9017338b7eaa98c8fe45c",
		ClaimCount:  null.IntFrom(3),
		ClaimIDList: null.StringFrom(`["a266be0af7aa77a802e9017338b7eaa98c8fe45c","b266be0af7aa77a802e9017338b7eaa98c8fe45c","b366be0af7aa77a802e9017338b7eaa98c8fe45c"]`),
	})
	if !ok {
		t.Fatal("expected derived URL")
	}
	want := "/basterd-bitch:b2"
	if got != want {
		t.Fatalf("unexpected derived path: got %q, want %q", got, want)
	}
}

func TestBuildContentURLAddsMediaExtension(t *testing.T) {
	playerEndpoint = "https://player.odycdn.com/"
	t.Cleanup(func() { playerEndpoint = "" })

	got := buildContentURL(&chainquery.Claim{
		Name:        "basterd-bitch",
		ClaimID:     "b266be0af7aa77a802e9017338b7eaa98c8fe45c",
		SdHash:      "181752abcdef",
		ContentType: null.StringFrom("video/mp4"),
	})
	want := "https://player.odycdn.com/api/v3/streams/free/basterd-bitch/b266be0af7aa77a802e9017338b7eaa98c8fe45c/181752.mp4"
	if got != want {
		t.Fatalf("unexpected content URL: got %q, want %q", got, want)
	}
}

func TestNormalizeHTTPURLTrimsWhitespace(t *testing.T) {
	got, ok := normalizeHTTPURL("\thttps://i.ytimg.com/vi/vLM0OL_1Xuw/maxresdefault.jpg \n")
	if !ok {
		t.Fatal("expected trimmed HTTP URL to be valid")
	}
	want := "https://i.ytimg.com/vi/vLM0OL_1Xuw/maxresdefault.jpg"
	if got != want {
		t.Fatalf("unexpected normalized URL: got %q, want %q", got, want)
	}
}

func TestLogSafeValueTruncatesAndScrubs(t *testing.T) {
	got := logSafeValue("\t" + strings.Repeat("a", invalidURLLogLimit+10) + "\n")
	want := strings.Repeat("a", invalidURLLogLimit) + "..."
	if got != want {
		t.Fatalf("unexpected log-safe value: got %q, want %q", got, want)
	}
}

func TestSitemapThumbnailURLSkipsUntrustedByDefault(t *testing.T) {
	thumbnailPolicy = thumbnailPolicyTrusted
	trustedThumbnailHostSet = parseTrustedThumbnailHosts("thumbnails.lbry.com")
	t.Cleanup(func() {
		thumbnailPolicy = thumbnailPolicyTrusted
		trustedThumbnailHostSet = map[string]bool{}
	})

	got, reason := sitemapThumbnailURL("https://example.com/thumb.jpg")
	if reason != thumbnailSkipUntrusted || got != "" {
		t.Fatalf("expected untrusted thumbnail skip, got url=%q reason=%v", got, reason)
	}

	got, reason = sitemapThumbnailURL("https://thumbnails.lbry.com/example.jpg")
	if reason != thumbnailSkipNone || got == "" {
		t.Fatalf("expected trusted thumbnail, got url=%q reason=%v", got, reason)
	}
}

func TestSitemapThumbnailURLProbesExternalThumbnails(t *testing.T) {
	thumbnailPolicy = thumbnailPolicyProbeExternal
	trustedThumbnailHostSet = map[string]bool{}
	thumbnailReachabilityCache = map[string]bool{}
	thumbnailProbe = func(raw string) bool { return raw == "https://example.com/thumb.jpg" }
	t.Cleanup(func() {
		thumbnailPolicy = thumbnailPolicyTrusted
		trustedThumbnailHostSet = map[string]bool{}
		thumbnailReachabilityCache = map[string]bool{}
		thumbnailProbe = probeThumbnail
	})

	got, reason := sitemapThumbnailURL("https://example.com/thumb.jpg")
	if reason != thumbnailSkipNone || got == "" {
		t.Fatalf("expected reachable thumbnail, got url=%q reason=%v", got, reason)
	}

	got, reason = sitemapThumbnailURL("https://example.com/missing.jpg")
	if reason != thumbnailSkipUnreachable || got != "" {
		t.Fatalf("expected unreachable thumbnail skip, got url=%q reason=%v", got, reason)
	}
}

func TestParseTags(t *testing.T) {
	got := parseTags(`[{"name":"Mature"},{"value":"c:unlisted"}]`)
	want := []string{"mature", "c:unlisted"}
	if len(got) != len(want) {
		t.Fatalf("unexpected tag count: got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("unexpected tags: got %v, want %v", got, want)
		}
	}
}

func TestShouldSkipClaimMatureText(t *testing.T) {
	excludeMature = true
	excludeMatureText = true
	excludeRestricted = true
	t.Cleanup(func() {
		excludeMature = true
		excludeMatureText = true
		excludeRestricted = true
	})

	if !shouldSkipClaim(&chainquery.Claim{Title: "Some blowjob spam"}) {
		t.Fatal("expected mature title to be skipped")
	}
	if shouldSkipClaim(&chainquery.Claim{Title: "Classical music"}) {
		t.Fatal("did not expect partial mature term match to be skipped")
	}
}
