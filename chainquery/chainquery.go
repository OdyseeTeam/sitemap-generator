package chainquery

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"odysee-sitemap-generator/configs"

	_ "github.com/go-sql-driver/mysql"
	"github.com/lbryio/lbry.go/v2/extras/errors"
	"github.com/lbryio/lbry.go/v2/extras/null"
	"github.com/sirupsen/logrus"
)

type CQApi struct {
	dbConn       *sql.DB
	cache        *sync.Map
	claimColumns map[string]bool
}

var instance *CQApi
var ClaimNotFoundErr = errors.Base("claim not found")

func Init() (*CQApi, error) {
	if instance != nil {
		return instance, nil
	}
	db, err := connect()
	if err != nil {
		return nil, err
	}
	instance = &CQApi{
		cache:        &sync.Map{},
		dbConn:       db,
		claimColumns: make(map[string]bool),
	}
	if err := instance.loadClaimColumns(); err != nil {
		logrus.Warnf("could not inspect claim table columns, optional sitemap fields disabled: %v", err)
	}
	return instance, nil
}

func connect() (*sql.DB, error) {
	db, err := sql.Open("mysql", fmt.Sprintf("%s:%s@tcp(%s)/%s?parseTime=true", configs.Configuration.Chainquery.User, configs.Configuration.Chainquery.Password, configs.Configuration.Chainquery.Host, configs.Configuration.Chainquery.Database))
	return db, errors.Err(err)
}

type Claim struct {
	ClaimID              string      `json:"claim_id"`
	Name                 string      `json:"name"`
	CanonicalURL         null.String `json:"canonical_url"`
	ShortURL             null.String `json:"short_url"`
	ClaimCount           null.Int    `json:"claim_count"`
	ClaimIDList          null.String `json:"claim_id_list"`
	PublisherID          null.String `json:"publisher_id"`
	PublisherName        null.String `json:"publisher_name"`
	PublisherClaimCount  null.Int    `json:"publisher_claim_count"`
	PublisherClaimIDList null.String `json:"publisher_claim_id_list"`
	ThumbnailURL         string      `json:"thumbnail_url"`
	Title                string      `json:"title"`
	Description          null.String `json:"description"`
	SdHash               string      `json:"sd_hash"`
	ContentType          null.String `json:"content_type"`
	Tags                 null.String `json:"tags"`
	Duration             null.Int    `json:"duration"`
	ReleaseTime          null.Int64  `json:"release_time"`
	TransactionTime      int64       `json:"transaction_time"`
}

func (c *CQApi) GetVideoStreams() ([]*Claim, error) {
	query := fmt.Sprintf(`SELECT %s
%s
where claim.bid_state = ?
  and claim.claim_type = ?
  and claim.title != ?
  and claim.content_type like ?
  and claim.fee_address is null
  and claim.thumbnail_url is not null`, c.claimSelectColumns(false), c.claimFromClause())
	rows, err := c.dbConn.Query(query, "controlling", 1, "", "video/%")
	if err != nil {
		return nil, errors.Err(err)
	}
	defer rows.Close()

	claims := make([]*Claim, 0, 100000)
	for rows.Next() {
		var claim Claim
		err = rows.Scan(&claim.ClaimID, &claim.Name, &claim.CanonicalURL, &claim.ShortURL, &claim.ClaimCount, &claim.ClaimIDList, &claim.PublisherID, &claim.PublisherName, &claim.PublisherClaimCount, &claim.PublisherClaimIDList, &claim.ThumbnailURL, &claim.Title, &claim.Description, &claim.SdHash, &claim.ContentType, &claim.Tags, &claim.Duration, &claim.ReleaseTime, &claim.TransactionTime)
		if err != nil {
			return nil, errors.Err(err)
		}
		claims = append(claims, &claim)
	}
	err = rows.Err()
	if err != nil {
		return nil, errors.Err(err)
	}
	return claims, nil
}

func (c *CQApi) GetVideoStreamsBatch(prevId, limit uint64, since time.Time) ([]*Claim, uint64, error) {
	logrus.Infof("processing batch with ids %d - %d", prevId, prevId+limit)
	query := fmt.Sprintf(`SELECT %s
%s
where claim.id > ?
  and claim.bid_state = ?
  and claim.claim_type = ?
  and claim.title != ?
  and claim.content_type like ?
  and claim.fee_address is null
  and claim.thumbnail_url is not null
  and claim.transaction_time > ?
  order by claim.id
  limit ?`, c.claimSelectColumns(true), c.claimFromClause())
	rows, err := c.dbConn.Query(query, prevId, "controlling", 1, "", "video/%", since.Unix(), limit)
	if err != nil {
		return nil, prevId, errors.Err(err)
	}
	defer rows.Close()
	//prevId += limit
	claims := make([]*Claim, 0, limit)
	for rows.Next() {
		var claim Claim
		var lastId uint64
		err = rows.Scan(&lastId, &claim.ClaimID, &claim.Name, &claim.CanonicalURL, &claim.ShortURL, &claim.ClaimCount, &claim.ClaimIDList, &claim.PublisherID, &claim.PublisherName, &claim.PublisherClaimCount, &claim.PublisherClaimIDList, &claim.ThumbnailURL, &claim.Title, &claim.Description, &claim.SdHash, &claim.ContentType, &claim.Tags, &claim.Duration, &claim.ReleaseTime, &claim.TransactionTime)
		if err != nil {
			return nil, prevId, errors.Err(err)
		}
		claims = append(claims, &claim)
		if lastId > prevId {
			prevId = lastId
		}
	}
	err = rows.Err()
	if err != nil {
		return nil, prevId, errors.Err(err)
	}
	return claims, prevId, nil
}

func (c *CQApi) GetTopID() (uint64, error) {
	query := `SELECT id
FROM claim
order by id desc limit 1`
	row := c.dbConn.QueryRow(query)
	var id uint64
	err := row.Scan(&id)
	if err != nil {
		if err == sql.ErrNoRows {
			return 0, nil
		}
		return 0, errors.Err(err)
	}
	return id, nil
}

func (c *CQApi) HasClaimColumn(name string) bool {
	return c.claimColumns[name]
}

func (c *CQApi) ClaimColumns() []string {
	columns := make([]string, 0, len(c.claimColumns))
	for column := range c.claimColumns {
		columns = append(columns, column)
	}
	sort.Strings(columns)
	return columns
}

func (c *CQApi) loadClaimColumns() error {
	rows, err := c.dbConn.Query(`SELECT COLUMN_NAME
FROM information_schema.COLUMNS
WHERE TABLE_SCHEMA = DATABASE()
  AND TABLE_NAME = 'claim'`)
	if err != nil {
		return errors.Err(err)
	}
	defer rows.Close()

	for rows.Next() {
		var columnName string
		if err := rows.Scan(&columnName); err != nil {
			return errors.Err(err)
		}
		c.claimColumns[columnName] = true
	}
	return errors.Err(rows.Err())
}

func (c *CQApi) claimSelectColumns(includeID bool) string {
	columns := []string{}
	if includeID {
		columns = append(columns, "claim.id")
	}
	columns = append(columns,
		"claim.claim_id",
		"claim.name",
		c.optionalColumn("claim", "canonical_url", "canonical_url"),
		c.optionalColumn("claim", "short_url", "short_url"),
		c.optionalColumn("claim", "claim_count", "claim_count"),
		c.optionalColumn("claim", "claim_id_list", "claim_id_list"),
		c.optionalColumn("claim", "publisher_id", "publisher_id"),
		c.optionalPublisherColumn("name", "publisher_name"),
		c.optionalPublisherColumn("claim_count", "publisher_claim_count"),
		c.optionalPublisherColumn("claim_id_list", "publisher_claim_id_list"),
		"claim.thumbnail_url",
		"claim.title",
		"claim.description",
		"claim.sd_hash",
		"claim.content_type",
		c.optionalColumn("claim", "tags", "tags"),
		"claim.duration",
		"claim.release_time",
		"claim.transaction_time",
	)
	return strings.Join(columns, ", ")
}

func (c *CQApi) claimFromClause() string {
	if c.HasClaimColumn("publisher_id") {
		return "FROM claim LEFT JOIN claim AS publisher ON publisher.claim_id = claim.publisher_id"
	}
	return "FROM claim"
}

func (c *CQApi) optionalColumn(tableAlias, name, resultAlias string) string {
	if c.HasClaimColumn(name) {
		return fmt.Sprintf("%s.%s AS %s", tableAlias, name, resultAlias)
	}
	return fmt.Sprintf("NULL AS %s", resultAlias)
}

func (c *CQApi) optionalPublisherColumn(name, resultAlias string) string {
	if c.HasClaimColumn("publisher_id") && c.HasClaimColumn(name) {
		return fmt.Sprintf("publisher.%s AS %s", name, resultAlias)
	}
	return fmt.Sprintf("NULL AS %s", resultAlias)
}

func (c *CQApi) GetIdFor(timeStamp time.Time) (uint64, error) {
	query := `SELECT id
FROM claim
 where transaction_time > ?
  and bid_state = ?
  and claim_type = ?
  and title != ?
  and content_type like ?
  and fee_address is null
  and thumbnail_url is not null
order by id limit 1`
	row := c.dbConn.QueryRow(query, timeStamp.Unix(), "controlling", 1, "", "video/%")
	var id uint64
	err := row.Scan(&id)
	if err != nil {
		if err == sql.ErrNoRows {
			return 0, nil
		}
		return 0, errors.Err(err)
	}
	return id, nil
}
