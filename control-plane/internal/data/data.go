package data

import (
	"context"
	"database/sql"
	"time"

	"github.com/apigo-labs/gateway-control-plane/internal/conf"
	"github.com/apigo-labs/gateway-control-plane/internal/log"
	"github.com/apigo-labs/gateway-control-plane/internal/zaplog"
	"github.com/redis/go-redis/v9"
	"go.uber.org/zap"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Data holds the shared datastore handles.
//
//   - primary   : PostgreSQL primary pool (all OLTP writes + physical Usage INSERT)
//   - analytics : PostgreSQL analytics-replica pool (historical Usage, Logs,
//     Billing Records and Audit Log reads).
//     Falls back to the primary when no analytics DSN is configured
//     (single-instance dev/local mode).
//   - rdb       : Redis (sessions cache, abuse throttling, idempotency,
//     spending admission, and usage hot cache).
type Data struct {
	lyraContentCaptureTTLSeconds int
	lyraContentRedis             redis.UniversalClient
	primary                      *gorm.DB
	analytics                    *gorm.DB
	rdb                          redis.UniversalClient
}

func NewData(c *conf.Data, logger log.Logger, zapLogger *zap.Logger) (*Data, func(), error) {
	helper := log.NewHelper(logger)

	primary, err := gorm.Open(postgres.Open(c.Database.PrimaryDSN), &gorm.Config{
		Logger: zaplog.NewGORMLogger(zapLogger),
	})
	if err != nil {
		return nil, nil, err
	}
	if sqlPrimary, err := primary.DB(); err != nil {
		return nil, nil, err
	} else {
		configureSQLPool(sqlPrimary)
	}
	helper.Info("connected to postgres primary")

	analytics := primary
	if c.Database != nil && c.Database.AnalyticsDSN != "" {
		analyticsDB, err := gorm.Open(postgres.Open(c.Database.AnalyticsDSN), &gorm.Config{
			Logger: zaplog.NewGORMLogger(zapLogger),
		})
		if err != nil {
			helper.Warnw("msg", "postgres analytics replica connect failed, fallback to primary", "err", err)
		} else if sqlAnalyticsDB, err := analyticsDB.DB(); err != nil {
			helper.Warnw("msg", "postgres analytics replica sql db failed, fallback to primary", "err", err)
		} else if err := sqlAnalyticsDB.Ping(); err != nil {
			helper.Warnw("msg", "postgres analytics replica ping failed, fallback to primary", "err", err)
			_ = sqlAnalyticsDB.Close()
		} else {
			configureSQLPool(sqlAnalyticsDB)
			analytics = analyticsDB
			helper.Info("connected to postgres analytics replica")
		}
	}

	rdb := newRedisUniversalClient(c.Redis)
	if err := rdb.Ping(context.Background()).Err(); err != nil {
		return nil, nil, err
	}
	helper.Infow("msg", "connected to redis", "tls", c.Redis != nil && c.Redis.TLS)

	data := &Data{
		lyraContentCaptureTTLSeconds: c.LyraContentCaptureTTLSeconds,
		primary:                      primary,
		analytics:                    analytics,
		rdb:                          rdb,
	}

	if data.lyraContentCaptureTTLSeconds > 0 {
		data.lyraContentRedis = newLyraContentRedis(c.Redis)
	}

	cleanup := func() {
		helper.Info("closing data resources")
		if data.lyraContentRedis != nil {
			_ = data.lyraContentRedis.Close()
		}
		_ = rdb.Close()
		if sqlDB, err := primary.DB(); err == nil {
			_ = sqlDB.Close()
		}
		if analytics != nil && analytics != primary {
			if sqlAnalyticsDB, err := analytics.DB(); err == nil {
				_ = sqlAnalyticsDB.Close()
			}
		}
	}

	return data, cleanup, nil
}

func configureSQLPool(db *sql.DB) {
	db.SetMaxOpenConns(50)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(30 * time.Minute)
	db.SetConnMaxIdleTime(5 * time.Minute)
}

// primaryDB returns the OLTP primary connection (writes + transactional reads).
func (d *Data) primaryDB() *gorm.DB {
	return d.primary
}

// analyticsDB returns the analytics-replica connection for historical and
// analytical queries. Falls back to the primary when no replica is configured.
func (d *Data) analyticsDB() *gorm.DB {
	if d.analytics != nil {
		return d.analytics
	}
	return d.primary
}
