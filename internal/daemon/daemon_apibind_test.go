package daemon

import (
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/config"
)

func TestInitAPIServer_PortInUseFailsStart(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = busy.Close() })

	cfg := config.Default()
	cfg.API.Enabled = true
	cfg.API.Host = "127.0.0.1"
	cfg.API.Port = busy.Addr().(*net.TCPAddr).Port
	d := silentDaemon2(t, cfg)

	err = d.initAPIServer()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "API server failed to bind")
	assert.Nil(t, d.apiServer, "a server that could not bind must not be published")
}

func TestInitAPIServer_BindsBeforeLaunch(t *testing.T) {
	cfg := config.Default()
	cfg.API.Enabled = true
	cfg.API.Host = "127.0.0.1"
	cfg.API.Port = 0
	d := silentDaemon2(t, cfg)

	require.NoError(t, d.initAPIServer())
	require.NotNil(t, d.apiServer)
	t.Cleanup(func() { _ = d.apiServer.Stop() })

	addr := d.apiServer.BoundAddress()
	require.NotEmpty(t, addr, "initAPIServer must bind before run launches the server")
	_, err := net.Listen("tcp", addr)
	assert.Error(t, err, "the port must already be held by the daemon")
}
