//go:build unix

package probe

import (
	"context"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/anstrom/scanorama/internal/capability"
)

type writeFunc func(context.Context, Observation) (bool, error)

func (f writeFunc) WriteObservation(ctx context.Context, o Observation) (bool, error) {
	return f(ctx, o)
}

func testLimits() Limits {
	return Limits{Concurrency: 2, AttemptsPerHost: 2, ProbeTimeout: time.Second, HostTimeout: 2 * time.Second}
}

func testHost() Host {
	return Host{ID: uuid.New(), Address: netip.MustParseAddr("127.0.0.1"),
		PortState: func(Endpoint) State { return Open },
		CanProbe:  func(context.Context, uuid.UUID, string, string) (string, error) { return "snapshot", nil }}
}

// Echoing the request identifies the plugin that produced each reply.
func echoPort(t *testing.T) uint16 {
	t.Helper()
	conn, addr := udpLoopback(t)
	go func() {
		var buf [128]byte
		for {
			n, peer, err := conn.ReadFromUDP(buf[:])
			if err != nil {
				return
			}
			if _, err = conn.WriteToUDP(buf[:n], peer); err != nil {
				return
			}
		}
	}()
	return addr.Port()
}

func synthetic(id string, port uint16) Plugin {
	return Plugin{
		Name:        "Test plugin",
		Description: "Sends a test request and checks the reply.",
		ID:          id, UDPPort: port,
		Trigger: func(Evidence) bool { return true }, Capabilities: []string{"http.title"},
		Request: func(context.Context, Target) ([]byte, error) { return []byte(id), nil },
		Decode: func(_ context.Context, _ Target, reply []byte) ([]Value, error) {
			return []Value{{Capability: "http.title", Text: string(reply)}}, nil
		},
	}
}

func TestRegistryValidation(t *testing.T) {
	writer := writeFunc(func(context.Context, Observation) (bool, error) { return true, nil })
	limits := testLimits()
	first := synthetic("one", 1)
	for _, ids := range [][]string{nil, {"http.title", "unreviewed"}, {"http.title", "http.title"}} {
		p := synthetic("two", 1)
		p.Capabilities = ids
		e, err := New(limits, writer, first, p)
		require.Error(t, err)
		assert.False(t, e.Enabled())
	}
	_, err := New(limits, writer, first, first)
	require.Error(t, err)
	_, err = New(limits, writer, synthetic("bad id", 1))
	require.Error(t, err)
	_, err = New(limits, writer, synthetic("one", 0))
	require.Error(t, err)
	_, err = New(Limits{}, writer, first)
	require.Error(t, err)
	_, err = New(limits, nil, first)
	require.Error(t, err)
	e, err := New(limits, writer)
	require.NoError(t, err)
	assert.False(t, e.Enabled())
	assert.Empty(t, e.Run(t.Context(), []Host{testHost()}, nil))
}

func TestEngineObservations(t *testing.T) {
	port := echoPort(t)
	host := testHost()
	host.MAC = "02:00:00:00:00:01"
	host.NetworkID = uuid.New()
	snapshots := []string{"before-first", "before-second"}
	checks := 0
	host.CanProbe = func(context.Context, uuid.UUID, string, string) (string, error) {
		checks++
		return snapshots[checks-1], nil
	}
	host.PortState = func(p Endpoint) State {
		assert.Equal(t, Endpoint{Protocol: "udp", Port: port}, p)
		return OpenOrFiltered
	}
	first, second := synthetic("first", port), synthetic("second", port)
	first.AllowOpenFiltered, second.AllowOpenFiltered = true, true
	target := Target{Protocol: "udp", Endpoint: netip.AddrPortFrom(host.Address, port),
		State: OpenOrFiltered, MAC: host.MAC}
	first.Trigger = func(got Evidence) bool { return assert.Equal(t, OpenOrFiltered, got.State) }
	var decoded time.Time
	decode := first.Decode
	first.Decode = func(ctx context.Context, tgt Target, b []byte) ([]Value, error) {
		decoded = time.Now()
		return decode(ctx, tgt, b)
	}
	var saved []Observation
	writer := writeFunc(func(_ context.Context, o Observation) (bool, error) {
		saved = append(saved, o)
		return true, nil
	})
	e, err := New(testLimits(), writer, first, second)
	require.NoError(t, err)
	start := time.Now()
	require.Equal(t, []uuid.UUID{host.ID}, e.Run(t.Context(), []Host{host, host}, nil))
	require.Len(t, saved, 2)
	assert.True(t, saved[0].ObservedAt.Compare(start) >= 0 && !saved[0].ObservedAt.After(decoded))
	for i, name := range []string{"first", "second"} {
		o := saved[i]
		assert.Equal(t, host.ID, o.HostID)
		assert.Equal(t, host.NetworkID, o.NetworkID)
		assert.Equal(t, snapshots[i], o.Snapshot)
		assert.Equal(t, target, o.Target)
		assert.Equal(t, name, o.Source)
		assert.Equal(t, []capability.StoredFact{{
			Source: "http.title", ParserRef: "enrichment.extractHTTPTitle", Value: name,
		}}, o.Facts)
	}
}

func TestEngineEligibilityAndBudget(t *testing.T) {
	var requests atomic.Int32
	p := synthetic("eligible", 1)
	p.Request = func(context.Context, Target) ([]byte, error) { requests.Add(1); return nil, assert.AnError }
	skip, next := p, p
	skip.ID, skip.Trigger = "skip", func(Evidence) bool { return false }
	next.ID = "over-budget"
	limits := testLimits()
	limits.AttemptsPerHost = 1
	writer := writeFunc(func(context.Context, Observation) (bool, error) {
		t.Error("unexpected write")
		return false, nil
	})
	e, err := New(limits, writer, skip, p, next)
	require.NoError(t, err)
	closed, filtered, broadcast, missing := testHost(), testHost(), testHost(), testHost()
	closed.PortState = func(Endpoint) State { return Ineligible }
	filtered.PortState = func(Endpoint) State { return OpenOrFiltered }
	broadcast.Address = netip.MustParseAddr("127.0.0.255")
	missing.PortState = nil
	prefixes := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/24")}
	broken := testHost()
	broken.PortState = func(Endpoint) State { panic("lookup failed") }
	e.Run(t.Context(), []Host{{}, closed, filtered, broadcast, missing, broken}, prefixes)
	assert.Zero(t, requests.Load())
	e.Run(t.Context(), []Host{testHost(), testHost()}, prefixes)
	assert.EqualValues(t, 2, requests.Load(), "only eligible attempts consume each host's budget, including failure")
}

func TestEngineRejectsWholeReply(t *testing.T) {
	port := echoPort(t)
	for _, bad := range []Value{
		{Capability: "other", Text: "undeclared"},
		{Capability: "http.title", Text: "\x00"},
		{Capability: "http.title", Text: "\xff"},
		{Capability: "http.title", Text: "  "},
		{Capability: "http.title", Text: strings.Repeat("x", maxDatagram)},
	} {
		p := synthetic("bad", port)
		decoded := false
		p.Decode = func(context.Context, Target, []byte) ([]Value, error) {
			decoded = true
			return []Value{{Capability: "http.title", Text: "valid"}, bad}, nil
		}
		writer := writeFunc(func(context.Context, Observation) (bool, error) {
			t.Error("partial write")
			return true, nil
		})
		e, err := New(testLimits(), writer, p)
		require.NoError(t, err)
		assert.Empty(t, e.Run(t.Context(), []Host{testHost()}, nil))
		assert.True(t, decoded)
	}
}

func TestEngineFailureIsolation(t *testing.T) {
	port := echoPort(t)
	broken := synthetic("panic", port)
	broken.Decode = func(context.Context, Target, []byte) ([]Value, error) { panic("decoder failed") }
	var writes []string
	writer := writeFunc(func(_ context.Context, o Observation) (bool, error) {
		writes = append(writes, o.Source)
		switch o.Source {
		case "failed":
			return false, assert.AnError
		case "unchanged":
			return false, nil
		default:
			return true, nil
		}
	})
	plugins := []Plugin{broken, synthetic("failed", port), synthetic("unchanged", port)}
	host := testHost()
	limits := testLimits()
	limits.AttemptsPerHost = 4
	e, err := New(limits, writer, plugins...)
	require.NoError(t, err)
	assert.Empty(t, e.Run(t.Context(), []Host{host}, nil))
	assert.Equal(t, []string{"failed", "unchanged"}, writes)
	writes = nil
	e, err = New(limits, writer, append(plugins, synthetic("success", port))...)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{host.ID}, e.Run(t.Context(), []Host{host}, nil))
	assert.Equal(t, []string{"failed", "unchanged", "success"}, writes)
}

func TestChangedIDsFollowScanOrder(t *testing.T) {
	first, second := testHost(), testHost()
	done := make(chan struct{})
	writer := writeFunc(func(ctx context.Context, o Observation) (bool, error) {
		if o.HostID == second.ID {
			close(done)
			return true, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-done:
			return true, nil
		}
	})
	e, err := New(testLimits(), writer, synthetic("report", echoPort(t)))
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{first.ID, second.ID}, e.Run(t.Context(), []Host{first, second}, nil))
}

func TestEngineCancellationPreservesChanges(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	limits := testLimits()
	limits.Concurrency = 1
	first, second := testHost(), testHost()
	var saved []uuid.UUID
	writer := writeFunc(func(_ context.Context, o Observation) (bool, error) {
		saved = append(saved, o.HostID)
		cancel()
		return true, nil
	})
	e, err := New(limits, writer, synthetic("report", echoPort(t)))
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{first.ID}, e.Run(ctx, []Host{first, second}, nil))
	assert.Equal(t, []uuid.UUID{first.ID}, saved)
}

func TestEngineDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := testLimits()
		limits.AttemptsPerHost = 3
		limits.HostTimeout = 1500 * time.Millisecond
		var elapsed []time.Duration
		start := time.Now()
		plugin := func(id string) Plugin {
			p := synthetic(id, 1)
			p.Request = func(ctx context.Context, _ Target) ([]byte, error) {
				<-ctx.Done()
				elapsed = append(elapsed, time.Since(start))
				return nil, ctx.Err()
			}
			return p
		}
		writer := writeFunc(func(context.Context, Observation) (bool, error) { return true, nil })
		e, err := New(limits, writer, plugin("one"), plugin("two"), plugin("three"))
		require.NoError(t, err)
		assert.Empty(t, e.Run(t.Context(), []Host{testHost()}, nil))
		assert.Equal(t, []time.Duration{limits.ProbeTimeout, limits.HostTimeout}, elapsed)
	})
}

func TestEngineSharesSlotsAndCancelsWhileQueued(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := testLimits()
		limits.Concurrency = 1
		var requests atomic.Int32
		p := synthetic("blocked", 1)
		p.Trigger = func(e Evidence) bool { return !e.ModelAnswered }
		p.Request = func(ctx context.Context, _ Target) ([]byte, error) {
			requests.Add(1)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		writer := writeFunc(func(context.Context, Observation) (bool, error) { return true, nil })
		e, err := New(limits, writer, p)
		require.NoError(t, err)
		first, stop := context.WithCancel(t.Context())
		defer stop()
		go e.Run(first, []Host{testHost()}, nil)
		synctest.Wait()
		ineligible := testHost()
		ineligible.PortState = func(Endpoint) State { return Ineligible }
		started := time.Now()
		assert.Empty(t, e.Run(t.Context(), []Host{ineligible}, nil))
		rejected := testHost()
		rejected.Evidence.ModelAnswered = true
		assert.Empty(t, e.Run(t.Context(), []Host{rejected}, nil))
		assert.Equal(t, started, time.Now(), "ineligible host waited for the busy slot")
		queued, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() { defer close(done); e.Run(queued, []Host{testHost()}, nil) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Error("queued scan did not return on cancellation")
		}
		assert.EqualValues(t, 1, requests.Load())
	})
}

func TestPolicyRecheckedForEveryExchange(t *testing.T) {
	port := echoPort(t)
	host := testHost()
	host.MAC = "02:00:00:00:00:01"
	checks := 0
	host.CanProbe = func(_ context.Context, id uuid.UUID, addr, mac string) (string, error) {
		assert.Equal(t, host.ID, id)
		assert.Equal(t, host.Address.String(), addr)
		assert.Equal(t, host.MAC, mac)
		checks++
		switch checks {
		case 1:
			return "stale", assert.AnError
		case 2:
			return "", nil
		default:
			return "snapshot", nil
		}
	}
	var sources []string
	writer := writeFunc(func(_ context.Context, o Observation) (bool, error) {
		sources = append(sources, o.Source)
		return true, nil
	})
	limits := testLimits()
	limits.AttemptsPerHost = 3
	engine, err := New(limits, writer, synthetic("error", port), synthetic("denied", port), synthetic("allowed", port))
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{host.ID}, engine.Run(t.Context(), []Host{host}, nil))
	assert.Equal(t, []string{"allowed"}, sources)
	host.CanProbe = nil
	assert.Empty(t, engine.Run(t.Context(), []Host{host}, nil))
	assert.Len(t, sources, 1)
}

func TestRunProbeRequiresNameAndDescription(t *testing.T) {
	for _, field := range []string{"name", "description"} {
		t.Run(field, func(t *testing.T) {
			p := synthetic("test.plugin", 1234)
			if field == "name" {
				p.Name = ""
			} else {
				p.Description = ""
			}
			_, err := register(&p)
			require.ErrorContains(t, err, "name and description")
		})
	}
}

func TestRunProbeSelectsOnlyRequestedPlugin(t *testing.T) {
	one, two := synthetic("test.one", 1234), synthetic("test.two", 5678)
	two.Trigger = func(e Evidence) bool { return e.IgnoreReplyWait }
	first, err := register(&one)
	require.NoError(t, err)
	second, err := register(&two)
	require.NoError(t, err)
	engine := &Engine{plugins: []registered{first, second}}
	host := &Host{
		OnlyPlugin: two.ID, Address: netip.MustParseAddr("192.0.2.1"),
		PortState: func(Endpoint) State { return Open },
	}
	require.Empty(t, engine.jobs(t.Context(), host))
	host.Evidence.IgnoreReplyWait = true
	jobs := engine.jobs(t.Context(), host)
	require.Len(t, jobs, 1)
	require.Equal(t, two.ID, jobs[0].ID)
}
