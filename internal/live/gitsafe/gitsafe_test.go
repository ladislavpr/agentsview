package gitsafe

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func off(name string) []string {
	return []string{
		"-c", "filter." + name + ".clean=",
		"-c", "filter." + name + ".process=",
		"-c", "filter." + name + ".required=false",
	}
}

func TestFiltersOffTurnsOffEachDriverTheRepoConfigures(t *testing.T) {
	config := "local\x00filter.plain.clean\ncat\x00" +
		"local\x00filter.plain.smudge\ncat\x00" +
		"worktree\x00filter.a.dotted.name.process\nx\x00" +
		"local\x00filter..clean\nx\x00" +
		"local\x00filter.required\ntrue\x00" +
		"global\x00filter.lfs.clean\ngit-lfs clean -- %f\x00" +
		"system\x00filter.sys.clean\ncat\x00"

	args, ok := FiltersOff([]byte(config))

	assert.True(t, ok)
	want := append(append(off("plain"), off("a.dotted.name")...), off("")...)
	assert.Equal(t, want, args, "the user's own drivers (global, system) stay on")
}

func TestFiltersOffRefusesANameItCannotExpress(t *testing.T) {
	_, ok := FiltersOff([]byte("local\x00filter.a=b.clean\ncat\x00"))
	assert.False(t, ok)
}

func TestFiltersOffWithoutDrivers(t *testing.T) {
	args, ok := FiltersOff(nil)
	assert.True(t, ok)
	assert.Empty(t, args)
}
