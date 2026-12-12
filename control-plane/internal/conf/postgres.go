package conf

import (
	"errors"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
)

func postgresDSN(raw string) (string, error) {
	if strings.Contains(raw, "${") {
		return "", errors.New("environment placeholders are unsupported")
	}
	if strings.HasPrefix(raw, "postgres://") || strings.HasPrefix(raw, "postgresql://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" || u.User == nil || u.User.Username() == "" || strings.TrimPrefix(u.Path, "/") == "" || u.Fragment != "" {
			return "", errors.New("expected a PostgreSQL DSN with explicit host, username, and database")
		}
		q, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return "", errors.New("invalid PostgreSQL DSN query")
		}
		for _, key := range []string{"passfile", "servicefile", "sslcert", "sslkey", "sslrootcert"} {
			if !q.Has(key) {
				q.Set(key, "")
			}
		}
		u.RawQuery = q.Encode()
		raw = u.String()
	} else {
		raw = "host='' user='' dbname='' passfile='' servicefile='' sslcert='' sslkey='' sslrootcert='' " + raw
	}
	cfg, err := pgx.ParseConfig(raw)
	if err != nil || cfg.Host == "" || cfg.User == "" || cfg.Database == "" {
		return "", errors.New("invalid PostgreSQL DSN or missing explicit host, username, or database")
	}
	return raw, nil
}
