package db

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestProbeNames(t *testing.T) {
	e := &HostEvidence{}
	e.MDNS.Name = "HPIABC123.local"
	e.ReverseNames = []ObservedName{{Name: "printer.example"}}
	assert.Equal(t, []string{"HPIABC123.local", "printer.example"}, probeEvidence(e).Names)
}
