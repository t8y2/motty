//go:build !js

package store

import (
	"database/sql"
	"database/sql/driver"
	"strings"

	"modernc.org/sqlite"
)

// sqliteDriverName registers a private sqlite driver for ai.db so custom
// search functions never affect the package-level "sqlite" driver or other
// databases in the same process.
const sqliteDriverName = "motty-ai-sqlite"

func init() {
	var drv sqlite.Driver
	drv.MustRegisterDeterministicScalarFunction("motty_ai_contains", 2, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		haystack, ok1 := args[0].(string)
		needle, ok2 := args[1].(string)
		if !ok1 || !ok2 {
			return int64(0), nil
		}
		if strings.Contains(strings.ToLower(haystack), needle) {
			return int64(1), nil
		}
		return int64(0), nil
	})
	sql.Register(sqliteDriverName, &drv)
}
