package identity

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestDisplayProducts(t *testing.T) {
	products := map[string]ProductInfo{
		"child": {Kind: "hardware"}, "parent": {Kind: "os"}, "app": {Kind: "software"},
	}
	lookup := func(id string) (ProductInfo, bool) {
		product, ok := products[id]
		return product, ok
	}
	child, parent, app := nullable("child"), nullable("parent"), nullable("app")
	suggested := Answer{State: AnswerUnidentified, Suggestions: []Suggestion{{ProductID: child}, {ProductID: parent}}}
	accepted := Answer{State: AnswerAccepted, ProductID: app, Label: app, Suggestions: suggested.Suggestions}
	host := HostIdentity{Hardware: suggested, OS: OSAnswer{Answer: Answer{
		State:   AnswerDisputed,
		Choices: []Choice{{ProductID: child, Label: child}, {ProductID: parent, Label: parent}, {}},
	}}, Software: []SoftwareAnswer{{Answer: accepted}, {Answer: accepted}}}
	membership := func() []string {
		host.Hardware.show(nil, nil, "")
		host.OS.show(nil, nil, "")
		for i := range host.Software {
			host.Software[i].show(nil, nil, "")
		}
		return host.membership(lookup)
	}
	assert.Equal(t, []string{"child", "parent", "app"}, membership())
	host.OS.Choices = append(host.OS.Choices, Choice{Family: nullable("Linux")})
	host.Hardware.State = AnswerReported
	host.Hardware.Label = nullable("Other")
	assert.Equal(t, []string{"app"}, membership())
	host.Hardware.State = AnswerUnknown
	host.Software = nil
	assert.Equal(t, []string{}, membership())
	host.Hardware.State = AnswerAccepted
	host.Hardware.ProductID = app
	assert.Empty(t, membership(), "a local ID reused for software is not hardware")
	host.Hardware.ProductID = nil
	host.Hardware.State = AnswerUnidentified
	assert.Equal(t, []string{"child"}, membership())
}
