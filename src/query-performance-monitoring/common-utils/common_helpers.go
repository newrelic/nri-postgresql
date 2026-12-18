package commonutils

import (
	"crypto/rand"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/newrelic/nri-postgresql/src/collection"
	"github.com/newrelic/nri-postgresql/src/metrics"
)

// re is a regular expression that matches single-quoted strings, numbers, or double-quoted strings
var re = regexp.MustCompile(`'[^']*'|\d+|".*?"`)

// GetDatabaseListInString returns the database names as a comma-separated list of safely quoted
// SQL string literals, suitable for interpolation into an IN (...) clause. Names are escaped
// because they are chosen by whoever can create databases on the monitored server.
func GetDatabaseListInString(dbMap collection.DatabaseList) string {
	if len(dbMap) == 0 {
		return ""
	}
	var quotedNames = make([]string, 0)
	for dbName := range dbMap {
		quotedNames = append(quotedNames, metrics.QuoteLiteral(dbName))
	}
	return strings.Join(quotedNames, ",")
}

// IsValidQueryID reports whether id is a canonical signed 64-bit integer, which is what
// pg_stat_statements/pg_stat_monitor expose as queryid. Query templates embed the ID unquoted
// (queryid = %s), so anything else must never reach them.
func IsValidQueryID(id string) bool {
	v, err := strconv.ParseInt(id, 10, 64)
	// Round-trip rejects forms ParseInt accepts but that are not canonical, e.g. "+1" or "007".
	return err == nil && strconv.FormatInt(v, 10) == id
}

func AnonymizeQueryText(query string) string {
	anonymizedQuery := re.ReplaceAllString(query, "?")
	return anonymizedQuery
}

// This function is used to generate a unique plan ID for a query
func GeneratePlanID() (string, error) {
	randomInt, err := rand.Int(rand.Reader, big.NewInt(RandomIntRange))
	if err != nil {
		return "", ErrUnExpectedError
	}
	currentTime := time.Now().Format(TimeFormat)
	result := fmt.Sprintf("%d-%s", randomInt.Int64(), currentTime)
	return result, nil
}

func AnonymizeAndNormalize(query string) string {
	reNumbers := regexp.MustCompile(`\d+`)
	cleanedQuery := reNumbers.ReplaceAllString(query, "?")

	reSingleQuotes := regexp.MustCompile(`'[^']*'`)
	cleanedQuery = reSingleQuotes.ReplaceAllString(cleanedQuery, "?")

	reDoubleQuotes := regexp.MustCompile(`"[^"]*"`)
	cleanedQuery = reDoubleQuotes.ReplaceAllString(cleanedQuery, "?")

	cleanedQuery = strings.ReplaceAll(cleanedQuery, "$", "")

	cleanedQuery = strings.ToLower(cleanedQuery)

	cleanedQuery = strings.ReplaceAll(cleanedQuery, ";", "")

	cleanedQuery = strings.TrimSpace(cleanedQuery)

	cleanedQuery = strings.Join(strings.Fields(cleanedQuery), " ")

	return cleanedQuery
}
