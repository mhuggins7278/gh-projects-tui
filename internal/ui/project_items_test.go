package ui

import (
	"reflect"
	"testing"

	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

func TestProjectItemsMembershipIndexTracksPagesAndReset(t *testing.T) {
	var state projectItemsState
	state.replaceProjectItems([]github.Item{readerItem("a"), readerItem("b")})
	if state.positionOf("a") != 0 || state.positionOf("c") != -1 {
		t.Fatal("initial lookup disagrees with root membership")
	}
	old := state
	state.appendProjectItems([]github.Item{readerItem("c")})
	if state.positionOf("c") != 2 || old.positionOf("c") != -1 {
		t.Fatal("appending a page changed an older index or lost the new item")
	}
	state.removeProjectItem("b")
	if state.positionOf("b") != -1 || state.positionOf("c") != 1 {
		t.Fatal("removal left a stale index")
	}
	state.replaceProjectItems([]github.Item{readerItem("c"), readerItem("a")})
	if ids := []string{state.items[0].ID, state.items[1].ID}; !reflect.DeepEqual(ids, []string{"c", "a"}) || state.positionOf("c") != 0 {
		t.Fatal("replacement did not preserve authoritative order")
	}
	state.replaceProjectItems(nil)
	if state.positionOf("a") != -1 || len(state.items) != 0 {
		t.Fatal("reset left stale membership")
	}
}
