package ui

import (
	"errors"
	"testing"

	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

func TestBoardWriteEffectsPreserveConfirmedBaseline(t *testing.T) {
	rejected := errors.New("denied")
	for _, scenario := range []struct {
		name            string
		result          mutationAttemptResult
		effect          boardWriteEffect
		status, firstID string
	}{
		{name: "confirmed", effect: boardWriteComplete, status: "b", firstID: "moving"},
		{name: "rejected", result: mutationAttemptResult{err: rejected}, effect: boardWriteComplete, status: "a", firstID: "anchor"},
		{name: "partially saved", result: mutationAttemptResult{err: rejected, fieldSaved: true}, effect: boardWriteComplete, status: "b", firstID: "anchor"},
		{name: "uncertain", result: mutationAttemptResult{err: rejected, ambiguous: true}, effect: boardWriteReadback, status: "a", firstID: "anchor"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			view := writableStatusView()
			view.Layout = github.BoardLayout
			items := []github.Item{combinedItem("anchor", "", "b"), combinedItem("moving", "", "a")}
			move := boardMutationIntent{kind: boardMutationMoveLane, itemID: "moving", destination: "option:b", description: "Move card"}
			next := boardMutationIntent{kind: boardMutationMoveLane, itemID: "moving", destination: "option:c", description: "Move card"}
			plan, err := resolveBoardMutationPlan(view, items, move)
			if err != nil || !plan.hasPosition || !plan.hasField {
				t.Fatalf("fixture did not plan both writes: %+v, %v", plan, err)
			}
			session := boardMutationSession{view: view, canonicalItems: items, intents: []boardMutationIntent{move, next}, plan: &plan}
			if got := session.acceptWriteResult(scenario.result); got != scenario.effect {
				t.Fatalf("effect = %v, want %v", got, scenario.effect)
			}
			index := projectItemIndex(session.canonicalItems, "moving")
			value, _ := itemFieldValue(view.GroupByFields[0], session.canonicalItems[index])
			if value.OptionID != scenario.status || session.canonicalItems[0].ID != scenario.firstID {
				t.Fatalf("confirmed baseline = %#v", session.canonicalItems)
			}
			if len(session.intents) != 2 || session.intents[1].destination != "option:c" || (session.attempt != nil) != (scenario.effect == boardWriteReadback) {
				t.Fatal("classifying this write changed a queued intent or lost the readback")
			}
		})
	}
}
