package database

import (
	"io"
	"log"
	"time"

	"gorm.io/gorm/logger"
)

// newLogger reports slow and failed queries without their values, which can
// contain client contacts and other private data. GORM ignores this for
// (*gorm.DB).Scan, so queries with parameters must use Find instead.
func newLogger(out io.Writer) logger.Interface {
	return logger.New(log.New(out, "\r\n", log.LstdFlags), logger.Config{
		SlowThreshold:        200 * time.Millisecond,
		LogLevel:             logger.Warn,
		ParameterizedQueries: true,
	})
}
