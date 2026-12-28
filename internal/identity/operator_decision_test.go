package identity

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	apierrors "github.com/anstrom/scanorama/internal/errors"
	"github.com/anstrom/scanorama/internal/productcatalog"
)

func testProducts(id string) (ProductInfo, bool) {
	kinds := map[string]productcatalog.Kind{testNginx: productcatalog.Software, testUbuntu: productcatalog.OS}
	kind, ok := kinds[id]
	return ProductInfo{Kind: kind, Name: id}, ok
}

func TestCheckedDecisionHasOneForm(t *testing.T) {
	endpoint := Endpoint{Address: "2001:DB8::0010", Transport: "TCP", Port: 443, VirtualHost: "App.Example.Test."}
	in := OperatorDecision{
		Action: ActionSelect, Kind: productcatalog.Software, Target: Target{Label: " Lab Tool "},
		Scope: Scope{ScopeEndpoint, endpoint}, Release: Release{Version: "1"}, Supersedes: []string{"d1"},
	}
	checked, err := CheckDecision(in, testProducts)
	require.NoError(t, err)
	d := checked.Decision()
	assert.Equal(t, Endpoint{"2001:db8::10", "tcp", 443, "app.example.test"}, d.Scope.Endpoint)
	assert.Equal(t, EndpointScope(endpoint), d.Scope)
	assert.Equal(t, " Lab Tool ", d.Target.Label)
	require.NoError(t, d.CheckAddress("2001:db8:0::10"))
	require.Error(t, d.CheckAddress(""))
	in.Supersedes[0] = "changed"
	assert.Equal(t, []string{"d1"}, d.Supersedes, "a checked decision doesn't change")
}

func TestCheckedOSPin(t *testing.T) {
	pin := OperatorDecision{
		Action: ActionSelect, Kind: productcatalog.OS, Scope: HostScope(), Target: Target{Label: " Lab OS "},
		Release: Release{Family: "FreeBSD", Version: " 14 "},
	}
	for name, test := range map[string]struct {
		target, want Target
	}{
		"label":       {Target{Label: " Lab OS "}, Target{Label: "Lab OS"}},
		"product":     {Target{ProductID: testUbuntu}, Target{ProductID: testUbuntu}},
		"just family": {Target{Label: "  "}, Target{}},
	} {
		pin.Target = test.target
		checked, err := CheckOSPin(pin, testProducts)
		require.NoError(t, err, name)
		assert.Equal(t, test.want, checked.Pin().Target, name)
		assert.Equal(t, Release{Family: "BSD", Version: "14"}, checked.Pin().Release, name)
	}
}

func TestScopeHasOneForm(t *testing.T) {
	scope := EndpointScope(Endpoint{Address: "::ffff:192.0.2.10", Transport: "TCP", Port: 443, VirtualHost: "A.test."})
	assert.Equal(t, Endpoint{"192.0.2.10", "tcp", 443, "a.test"}, scope.Endpoint)
	assert.Equal(t, scope, EndpointScope(scope.Endpoint))
	scope.VirtualHost = "."
	assert.Equal(t, scope, EndpointScope(scope.Endpoint), "a bad name is no endpoint without one")
}

// Labels are equal without case and outer spaces, whether compared or grouped.
func TestLabelsThatAreEqual(t *testing.T) {
	assert.Equal(t, Target{Label: "Lab Ä"}.key(), Target{Label: " LAB ä "}.key())
	assert.NotEqual(t, Target{Label: "S\u0131ra"}.key(), Target{Label: "Sira"}.key())
}

// The request examples cover the other refusals.
func TestCheckRefuses(t *testing.T) {
	pin := OperatorDecision{
		Action: ActionSelect, Kind: productcatalog.OS, Scope: HostScope(), Target: Target{Label: "Lab OS"},
		Release: Release{Family: "Linux"},
	}
	choice := OperatorDecision{
		Action: ActionSelect, Kind: productcatalog.Software, Target: Target{ProductID: testNginx},
		Scope: EndpointScope(Endpoint{Address: "192.0.2.10", Transport: "tcp", Port: 443}),
	}
	undo := OperatorDecision{Action: ActionRevoke, Supersedes: []string{"d1"}}
	for name, d := range map[string]OperatorDecision{
		"OS without a family":    with(pin, func(d *OperatorDecision) { d.Release.Family = "" }),
		"OS with an edition":     with(pin, func(d *OperatorDecision) { d.Release.Edition = "Server" }),
		"OS with two targets":    with(pin, func(d *OperatorDecision) { d.Target.ProductID = "ubuntu" }),
		"OS on an endpoint":      with(pin, func(d *OperatorDecision) { d.Scope = choice.Scope }),
		"OS with a long name":    with(pin, func(d *OperatorDecision) { d.Target.Label = strings.Repeat("x", 121) }),
		"software with a family": with(choice, func(d *OperatorDecision) { d.Release.Family = "Linux" }),
		"confirmed software":     with(choice, func(d *OperatorDecision) { d.Confirmed = true }),
		"rejection of a version": with(choice, func(d *OperatorDecision) {
			d.Action, d.Release.Version = ActionReject, "1"
		}),
		"software without a port":  with(choice, func(d *OperatorDecision) { d.Scope.Port = 0 }),
		"software on SCTP":         with(choice, func(d *OperatorDecision) { d.Scope.Transport = "sctp" }),
		"software on the host":     with(choice, func(d *OperatorDecision) { d.Scope = HostScope() }),
		"product of another kind":  with(choice, func(d *OperatorDecision) { d.Target.ProductID = testUbuntu }),
		"product that isn't there": with(choice, func(d *OperatorDecision) { d.Target.ProductID = "none" }),
		"OS that isn't there":      with(pin, func(d *OperatorDecision) { d.Target = Target{ProductID: "none"} }),
		"OS that is software":      with(pin, func(d *OperatorDecision) { d.Target = Target{ProductID: testNginx} }),
		"OS with one ID twice":     with(pin, func(d *OperatorDecision) { d.Supersedes = []string{"d1", "d1"} }),
		"choice with one ID twice": with(choice, func(d *OperatorDecision) {
			d.Supersedes = []string{"d2", "d1", "d2"}
		}),
		"undo with one ID twice":   with(undo, func(d *OperatorDecision) { d.Supersedes = []string{"d1", "d1"} }),
		"software without a name":  with(choice, func(d *OperatorDecision) { d.Scope.VirtualHost = "." }),
		"empty decision":           {},
		"undo with a target":       with(undo, func(d *OperatorDecision) { d.Target.Label = "x" }),
		"undo with a scope":        with(undo, func(d *OperatorDecision) { d.Scope = HostScope() }),
		"reason with a zero byte":  with(choice, func(d *OperatorDecision) { d.Reason = "a\x00b" }),
		"version that is no UTF-8": with(choice, func(d *OperatorDecision) { d.Release.Version = "\xff" }),
		"edition with a zero byte": with(choice, func(d *OperatorDecision) { d.Release.Edition = "\x00" }),
		"build with a zero byte":   with(choice, func(d *OperatorDecision) { d.Release.Build = "\x00" }),
		"host with a zero byte":    with(choice, func(d *OperatorDecision) { d.Scope.VirtualHost = "\x00" }),
		"product with a zero byte": with(choice, func(d *OperatorDecision) { d.Target.ProductID = "\x00" }),
		"undo of a zero byte":      with(undo, func(d *OperatorDecision) { d.Supersedes = []string{"\x00"} }),
		"label that is no UTF-8":   with(choice, func(d *OperatorDecision) { d.Target = Target{Label: "\xff"} }),
	} {
		_, err := CheckDecision(d, testProducts)
		if d.IsOSPin() {
			_, err = CheckOSPin(d, testProducts)
		}
		require.Error(t, err, name)
		assert.True(t, apierrors.IsCode(err, apierrors.CodeValidation), name)
	}
}

func with(d OperatorDecision, change func(*OperatorDecision)) OperatorDecision {
	change(&d)
	return d
}

// An OS has its own endpoint, and nothing else goes through it.
func TestOSPinsAreSeparate(t *testing.T) {
	pin := OperatorDecision{
		Action: ActionSelect, Kind: productcatalog.OS, Scope: HostScope(), Target: Target{ProductID: testUbuntu},
		Release: Release{Family: "Linux"},
	}
	_, err := CheckDecision(pin, testProducts)
	require.ErrorContains(t, err, "pinned")
	rejection := with(pin, func(d *OperatorDecision) { d.Action, d.Release = ActionReject, Release{} })
	_, err = CheckDecision(rejection, testProducts)
	require.NoError(t, err)
	_, err = CheckOSPin(rejection, testProducts)
	require.Error(t, err)
}
