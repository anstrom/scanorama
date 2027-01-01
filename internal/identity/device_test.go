package identity

import (
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDeviceShowsSuggestionsWithoutEstablishingThem(t *testing.T) {
	guess := Answer{State: AnswerUnidentified, Shown: &Shown{State: "suggested", Label: "Sample"}}
	local := HostIdentity{Hardware: guess, OS: OSAnswer{Answer: guess, NmapGuess: &ObservedItem{}}}
	members := []DeviceMember{{ID: "a", Result: &Resolution{Identity: local}}, {ID: "b", Result: &Resolution{}}}
	view := new(Resolver).Device(members)
	result := view.Display(members, local)
	require.NotNil(t, result.OS.Shown)
	require.False(t, result.OS.establishedOS().Known)
	require.Nil(t, view.Display(members, HostIdentity{}).OS.NmapGuess)
	require.NotNil(t, result.Hardware.Shown)
	require.NotNil(t, members[0].Result.Identity.OS.Shown)
	require.NotNil(t, members[0].Result.Identity.Hardware.Shown)
}

func TestDeviceApplicability(t *testing.T) {
	members := []DeviceMember{{ID: "a", Result: &Resolution{}},
		{ID: "z", Type: "printer", Source: "manual", Result: &Resolution{}}}
	for range 2 {
		require.Equal(t, OSEmbedded, new(Resolver).Device(members).Applicability)
		slices.Reverse(members)
	}
}

func TestDeviceApplicabilityIgnoresStoredInferences(t *testing.T) {
	r := new(Resolver)
	unknown := r.Resolve(&ResolverInput{}, time.Now())
	require.Equal(t, OSUndetermined, unknown.Identity.OS.Applicability)
	members := []DeviceMember{
		{ID: "a", Type: "router", Source: "inferred", Confidence: 98, Result: &unknown},
		{ID: "b", Type: "switch", Source: "inferred", Confidence: 5, Result: &unknown},
	}
	for range 2 {
		require.Equal(t, OSUndetermined, r.Device(members).Applicability)
		slices.Reverse(members)
	}
	known := r.Resolve(&ResolverInput{Host: HostFacts{DeviceType: "server"}}, time.Now())
	members[1].Result = &known
	require.Equal(t, OSGeneral, r.Device(members).Applicability)
	members[0].Source = "confirmed"
	require.Equal(t, OSEmbedded, r.Device(members).Applicability)
}

func TestDeviceIndependentConfidence(t *testing.T) {
	r := new(Resolver)
	printer := r.Resolve(&ResolverInput{Host: HostFacts{DeviceType: "printer", RoleConfidence: 75}}, time.Now())
	server := r.Resolve(&ResolverInput{Host: HostFacts{DeviceType: "server", RoleConfidence: 90}}, time.Now())
	a := DeviceMember{ID: "a", Type: "printer", Source: "inferred", Confidence: 95, Result: &printer}
	b := DeviceMember{ID: "b", Type: "server", Source: "inferred", Confidence: 50, Result: &server}
	unknown := DeviceMember{ID: "c", Type: "router", Source: "inferred", Confidence: 99, Result: &Resolution{}}
	for range 2 {
		// The shown printer takes priority even when the server has stronger
		// independent evidence. Only the third, unsupported role needs a fallback.
		require.Equal(t, OSEmbedded, r.Device([]DeviceMember{a, b}).Applicability)
		require.Equal(t, OSGeneral, r.Device([]DeviceMember{a, b, unknown}).Applicability)
		a.ID, b.ID = b.ID, a.ID
	}
}

func TestDevicePrefersModelOverItsFamily(t *testing.T) {
	r, _ := testResolver(t)
	member := func(id, product string, strength Strength, age time.Duration) DeviceMember {
		report := hardwareReport(product, "device", strength)
		report.ObservedAt = resolvedAt.Add(-age)
		result := r.Resolve(testInput(report), resolvedAt)
		return DeviceMember{ID: id, Result: &result}
	}
	family := member("a", "ubiquiti", StrengthHint, time.Hour)
	model := member("b", "ubiquiti-udr7", StrengthHint, 48*time.Hour)
	unrelated := member("c", "synology-ds923-plus", StrengthHint, 24*time.Hour)
	confirmedFamily := member("d", "ubiquiti", StrengthObserved, time.Hour)
	confirmedModel := member("e", "ubiquiti-udr7", StrengthObserved, 48*time.Hour)
	for _, tc := range []struct {
		name    string
		members []DeviceMember
		want    string
	}{
		{"older model", []DeviceMember{family, model}, "b"},
		{"unrelated products use the time", []DeviceMember{model, unrelated}, "c"},
		// The newest evidence says Ubiquiti. Its model must not lose to another brand.
		{"model keeps the time of its brand", []DeviceMember{family, model, unrelated}, "b"},
		{"confirmed model", []DeviceMember{confirmedFamily, confirmedModel}, "e"},
		{"confirmed brand outranks a guessed model", []DeviceMember{model, confirmedFamily}, "d"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for range len(tc.members) {
				require.Equal(t, tc.want, tc.members[r.Device(tc.members).Hardware].ID)
				tc.members = append(tc.members[1:], tc.members[0])
			}
		})
	}
	chosen := func(m DeviceMember, at time.Time) DeviceMember {
		m.Result = new(*m.Result)
		m.Result.Identity.Hardware.Source, m.Result.hardwareAt = new(SourceOperator), at
		return m
	}
	brand := chosen(family, resolvedAt)
	require.Equal(t, 1, r.Device([]DeviceMember{model, brand}).Hardware)
	require.Equal(t, 1, r.Device([]DeviceMember{chosen(model, resolvedAt.Add(-time.Hour)), brand}).Hardware)
}

func TestDeviceAnswers(t *testing.T) {
	now := time.Now()
	choice := func(at time.Time) *Resolution {
		return &Resolution{hardwareAt: at, Identity: HostIdentity{Hardware: Answer{
			State: AnswerAccepted, Source: new(SourceOperator),
		}}}
	}
	older := now.Add(-time.Hour)
	members := []DeviceMember{
		{ID: "a", Result: choice(older), Source: "manual", TypeAt: now},
		{ID: "b", Result: choice(now), Source: "confirmed", TypeAt: older},
		{ID: "c", Result: &Resolution{Identity: HostIdentity{Hardware: Answer{State: AnswerReported},
			OS: OSAnswer{Answer: Answer{State: AnswerAccepted}}}}},
	}
	for range 2 {
		selected := new(Resolver).Device(members)
		require.Equal(t, "a", members[selected.Role].ID)
		require.Equal(t, "b", members[selected.Hardware].ID)
		require.Equal(t, "c", members[selected.OS].ID)
		slices.Reverse(members)
	}
}
