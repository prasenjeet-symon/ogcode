package leofs

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/influxdata/telegraf/testutil"
)

func TestHiddenFailingServerDoesNotStopOthers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}

	script := `#!/bin/sh
case "$*" in
*brokenhost*) exit 1 ;;
esac
echo '.1.3.6.1.4.1.35450.15.1.0 = STRING: "manager_888@127.0.0.1"'
echo '.1.3.6.1.4.1.35450.15.2.0 = Gauge32: 186'
echo '.1.3.6.1.4.1.35450.15.3.0 = Gauge32: 46235519'
`
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "snmpwalk"), []byte(script), 0700))
	t.Setenv("PATH", dir)

	l := &LeoFS{
		Servers: []string{"brokenhost:4020", "goodhost:4020"},
	}

	var acc testutil.Accumulator
	_ = l.Gather(&acc)

	require.NotEmpty(t, acc.Errors)
	require.True(t, acc.HasMeasurement("leofs"))
}
