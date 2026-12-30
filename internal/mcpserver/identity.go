package mcpserver

import (
	"slices"

	"github.com/anstrom/scanorama/internal/identity"
)

const summarySoftwareLimit = 8

// Keep the server's answer structure together under untrusted. A label can
// come from a device, a local catalog or an operator, even on an accepted answer.
type identityView struct {
	Identity        *identity.HostIdentity `json:"identity,omitempty"`
	SoftwareOmitted int                    `json:"software_omitted,omitempty"`
}

func inventoryView(id identity.HostIdentity, limit int) identityView {
	if id.Hardware.State == "" && id.OS.State == "" && id.Software == nil {
		return identityView{}
	}
	omitted := max(0, len(id.Software)-limit)
	id.Software = slices.Clone(id.Software[:len(id.Software)-omitted])
	cleanAnswer(&id.Hardware)
	cleanAnswer(&id.OS.Answer)
	cleanFields(&id.OS.Family, &id.OS.Version)
	for i := range id.Software {
		s := &id.Software[i]
		cleanAnswer(&s.Answer)
		cleanFields(&s.Version, &s.Edition, &s.Build)
	}
	return identityView{Identity: &id, SoftwareOmitted: omitted}
}

func cleanFields(fields ...**string) {
	for _, field := range fields {
		if *field != nil {
			value := clean(**field)
			*field = &value
		}
	}
}

func cleanAnswer(a *identity.Answer) {
	cleanFields(&a.Label, &a.Description)
	if a.Shown != nil {
		shown := *a.Shown
		shown.Label, shown.Source = clean(shown.Label), clean(shown.Source)
		cleanFields(&shown.Family)
		if shown.Target != nil {
			target := *shown.Target
			cleanFields(&target.Label, &target.ProductID)
			shown.Target = &target
		}
		a.Shown = &shown
	}
	a.Scope.VirtualHost = clean(a.Scope.VirtualHost)
	if a.Evidence != nil {
		e := *a.Evidence
		e.Source = clean(e.Source)
		if e.Appliance != nil {
			app := *e.Appliance
			app.Maker, app.Model, app.Type = clean(app.Maker), clean(app.Model), clean(app.Type)
			e.Appliance = &app
		}
		a.Evidence = &e
	}
	a.Choices = slices.Clone(a.Choices)
	for i := range a.Choices {
		c := &a.Choices[i]
		cleanFields(&c.Label, &c.Family, &c.Version, &c.Edition, &c.Build)
	}
	a.Suggestions = slices.Clone(a.Suggestions)
	for i := range a.Suggestions {
		s := &a.Suggestions[i]
		cleanFields(&s.Family)
		s.Label = clean(s.Label)
		s.Evidence.Source = clean(s.Evidence.Source)
	}
	a.Rejected = slices.Clone(a.Rejected)
	for i := range a.Rejected {
		a.Rejected[i].Label = clean(a.Rejected[i].Label)
	}
}
