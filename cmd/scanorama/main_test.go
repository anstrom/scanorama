package main

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMain(m *testing.M) {
	os.Exit(m.Run())
}

func TestBuildVariables(t *testing.T) {
	t.Run("build variables have default values", func(t *testing.T) {
		assert.Equal(t, "dev", version)
		assert.Equal(t, "none", commit)
		assert.Equal(t, "unknown", buildTime)
	})
}
