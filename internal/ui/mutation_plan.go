package ui

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type boardMutationKind uint8

const (
	boardMutationMoveLane boardMutationKind = iota
	boardMutationReorder
	boardMutationSetField
)

type boardMutationIntent struct {
	field           github.Field
	value           github.FieldValueInput
	clear           bool
	forceFieldWrite bool
	kind            boardMutationKind
	itemID          string
	direction       int
	description     string
	// Requested column for a lane move. Row identity is
	// still resolved from current canonical state at dispatch.
	destination string
}

type boardMutationPlan struct {
	intent        boardMutationIntent
	projectID     string
	beforeItems   []github.Item
	issueID       string
	field         github.Field
	fieldValue    github.FieldValueInput
	hasField      bool
	clearField    bool
	hasPosition   bool
	positionAfter *string
	noOp          bool
}

func resolveBoardMutationPlan(view github.View, items []github.Item, intent boardMutationIntent, visibleIDs ...map[string]bool) (boardMutationPlan, error) {
	if view.Layout == github.RoadmapLayout {
		return boardMutationPlan{}, fmt.Errorf("timelines are read-only")
	}
	plan := boardMutationPlan{intent: intent, projectID: view.ProjectID}
	itemIndex := -1
	for index, item := range items {
		if item.ID == intent.itemID {
			itemIndex = index
			break
		}
	}
	if itemIndex < 0 {
		return boardMutationPlan{}, fmt.Errorf("card %q is no longer in the project", intent.itemID)
	}
	if items[itemIndex].Content != nil && items[itemIndex].Content.Kind == "Issue" {
		plan.issueID = items[itemIndex].Content.ID
	}
	if intent.kind == boardMutationSetField {
		if !view.ViewerCanUpdate || intent.field.ID == "" || !editableTableField(intent.field) {
			return boardMutationPlan{}, fmt.Errorf("field is not writable")
		}
		if intent.field.IsIssueField && (intent.field.IssueFieldID == "" || plan.issueID == "" || (items[itemIndex].Content.ViewerCanSetFields != nil && !*items[itemIndex].Content.ViewerCanSetFields)) {
			return boardMutationPlan{}, fmt.Errorf("issue field requires an accessible issue and field identity")
		}
		plan.field, plan.fieldValue, plan.clearField, plan.hasField = intent.field, intent.value, intent.clear, true
		satisfied, known := mutationFieldSatisfied(plan, items[itemIndex])
		plan.noOp = !intent.forceFieldWrite && known && satisfied
		return plan, nil
	}

	visible := map[string]bool(nil)
	if len(visibleIDs) > 0 {
		visible = visibleIDs[0]
	}
	viewItems := sortedItemsForView(&view, items)
	if visible != nil {
		filtered := make([]github.Item, 0, len(viewItems))
		for _, item := range viewItems {
			if visible[item.ID] {
				filtered = append(filtered, item)
			}
		}
		viewItems = filtered
	}
	lanes := lanesForView(&view, viewItems)
	if view.Layout == github.TableLayout {
		lanes = tableMutationLanes(&view, viewItems)
	}
	switch intent.kind {
	case boardMutationMoveLane:
		field, grouped := mutationGroupingField(&view)
		if !grouped || !writableMutationGroupingField(field) {
			return boardMutationPlan{}, fmt.Errorf("the saved grouping is no longer writable")
		}
		currentLane := -1
		for laneIndex, lane := range lanes {
			for _, laneItem := range lane.Items {
				if laneItem.ID == intent.itemID {
					currentLane = laneIndex
					break
				}
			}
			if currentLane >= 0 {
				break
			}
		}
		if currentLane < 0 {
			return boardMutationPlan{}, fmt.Errorf("card %q is no longer in a board lane", intent.itemID)
		}
		targetLane, ok := adjacentBoardLaneIndex(lanes, currentLane, intent.direction, &view)
		_, _, combined := boardCombinedFields(&view)
		if intent.destination != "" {
			ok = false
			for index, lane := range lanes {
				if lane.RowKey == lanes[currentLane].RowKey && laneColumnKey(lane, combined) == intent.destination {
					targetLane, ok = index, true
					break
				}
			}
		}
		if !ok {
			return boardMutationPlan{}, fmt.Errorf("card %q can no longer move in that direction", intent.itemID)
		}
		destination := &lanes[targetLane]
		currentKey, _ := itemGroupKey(field, items[itemIndex])
		destinationColumnKey := laneColumnKey(*destination, combined)
		destinationValueLane := *destination
		destinationValueLane.Key = destinationColumnKey
		value, clear, err := fieldValueInputForLane(field, destinationValueLane)
		if err != nil {
			return boardMutationPlan{}, err
		}
		if field.IsIssueField && (field.IssueFieldID == "" || plan.issueID == "") {
			return boardMutationPlan{}, fmt.Errorf("issue field requires an accessible issue")
		}
		plan.field = field
		plan.fieldValue = value
		plan.hasField = currentKey != destinationColumnKey
		plan.clearField = clear
		if positionOnly(&view) && view.Layout == github.BoardLayout {
			if plan.hasField && len(destination.Items) > 0 {
				plan.positionAfter = projectPredecessor(items, intent.itemID, destination.Items[0].ID)
				predecessor, _ := projectPredecessorID(items, intent.itemID)
				if plan.positionAfter == nil {
					plan.hasPosition = predecessor != ""
				} else {
					plan.hasPosition = predecessor != *plan.positionAfter
				}
			}
		} else if positionOnly(&view) {
			for index := len(destination.Items) - 1; index >= 0; index-- {
				if destination.Items[index].ID == intent.itemID {
					continue
				}
				after := destination.Items[index].ID
				predecessor, _ := projectPredecessorID(items, intent.itemID)
				if predecessor != after {
					plan.hasPosition = true
					plan.positionAfter = &after
				}
				break
			}
		}
		plan.noOp = !plan.hasField && !plan.hasPosition
		return plan, nil
	case boardMutationReorder:
		for _, field := range append(append([]github.Field(nil), view.GroupByFields...), view.VerticalGroupBy...) {
			if isMultiSelectField(field) {
				return boardMutationPlan{}, fmt.Errorf("multi-select groups cannot be manually reordered")
			}
		}
		if !positionOnly(&view) {
			return boardMutationPlan{}, fmt.Errorf("manual reorder is not available for this saved view")
		}
		currentLane := -1
		currentCard := -1
		for laneIndex, lane := range lanes {
			for cardIndex, card := range lane.Items {
				if card.ID == intent.itemID {
					currentLane, currentCard = laneIndex, cardIndex
					break
				}
			}
			if currentLane >= 0 {
				break
			}
		}
		if currentLane < 0 {
			return boardMutationPlan{}, fmt.Errorf("card %q is no longer in a board lane", intent.itemID)
		}
		targetCard := currentCard + intent.direction
		if targetCard < 0 || targetCard >= len(lanes[currentLane].Items) {
			return boardMutationPlan{}, fmt.Errorf("card %q can no longer move in that direction", intent.itemID)
		}
		var after *string
		if intent.direction > 0 {
			anchor := lanes[currentLane].Items[targetCard].ID
			after = &anchor
		} else {
			targetID := lanes[currentLane].Items[targetCard].ID
			after = projectPredecessor(items, intent.itemID, targetID)
		}
		plan.hasPosition = true
		plan.positionAfter = after
		return plan, nil
	default:
		return boardMutationPlan{}, fmt.Errorf("unknown board movement intent")
	}
}

func visibleBoardItemIDs(items []github.Item) map[string]bool {
	visible := make(map[string]bool, len(items))
	for _, item := range items {
		visible[item.ID] = true
	}
	return visible
}

func projectPredecessor(items []github.Item, movingID, targetID string) *string {
	filtered := make([]github.Item, 0, len(items))
	for _, item := range items {
		if item.ID != movingID {
			filtered = append(filtered, item)
		}
	}
	for index, item := range filtered {
		if item.ID != targetID {
			continue
		}
		if index == 0 {
			return nil
		}
		predecessor := filtered[index-1].ID
		return &predecessor
	}
	return nil
}

func applyBoardMutationPlan(items *[]github.Item, plan boardMutationPlan) {
	if plan.hasField {
		for index := range *items {
			if (*items)[index].ID != plan.intent.itemID {
				continue
			}
			if plan.clearField {
				(*items)[index].FieldValues = removeFieldValue((*items)[index].FieldValues, plan.field)
			} else {
				(*items)[index].FieldValues = replaceFieldValue((*items)[index].FieldValues, plan.field, plan.fieldValue)
			}
			break
		}
	}
	if plan.hasPosition {
		if plan.positionAfter == nil {
			*items = moveItemToTop(*items, plan.intent.itemID)
		} else {
			*items = moveItemAfter(*items, plan.intent.itemID, *plan.positionAfter)
		}
	}
}

type mutationPlanVerification struct {
	complete      bool
	known         bool
	appliedAny    bool
	unchanged     bool
	stablePartial bool
}

func verifyMutationPlan(plan boardMutationPlan, items []github.Item) mutationPlanVerification {
	verification := mutationPlanVerification{known: true}
	itemIndex := -1
	for index, item := range items {
		if item.ID == plan.intent.itemID {
			itemIndex = index
			break
		}
	}
	if itemIndex < 0 {
		return mutationPlanVerification{}
	}
	complete := true
	allUnchanged := true
	partialState := true
	beforeIndex := projectItemIndex(plan.beforeItems, plan.intent.itemID)
	preconditionKnown := beforeIndex >= 0
	if plan.hasField {
		fieldSatisfied, known := mutationFieldSatisfied(plan, items[itemIndex])
		if !known {
			verification.known = false
		}
		fieldUnchanged := false
		if beforeIndex >= 0 {
			beforeValue, beforeKnown := mutationFieldState(plan.field, plan.beforeItems[beforeIndex])
			currentValue, currentKnown := mutationFieldState(plan.field, items[itemIndex])
			if !beforeKnown {
				preconditionKnown = false
			}
			fieldUnchanged = beforeKnown && currentKnown && beforeValue == currentValue
		}
		if fieldSatisfied {
			verification.appliedAny = true
		} else {
			complete = false
		}
		allUnchanged = allUnchanged && !fieldSatisfied && fieldUnchanged
		partialState = partialState && (fieldSatisfied || fieldUnchanged)
	}
	if plan.hasPosition {
		positionSatisfied, known := mutationPositionSatisfied(plan, itemIndex, items)
		if !known {
			verification.known = false
		}
		beforePredecessor, beforeKnown := projectPredecessorID(plan.beforeItems, plan.intent.itemID)
		currentPredecessor, currentKnown := projectPredecessorID(items, plan.intent.itemID)
		if !beforeKnown {
			preconditionKnown = false
		}
		positionUnchanged := beforeKnown && currentKnown && beforePredecessor == currentPredecessor
		if positionSatisfied {
			verification.appliedAny = true
		} else {
			complete = false
		}
		allUnchanged = allUnchanged && !positionSatisfied && positionUnchanged
		partialState = partialState && (positionSatisfied || positionUnchanged)
	}
	verification.complete = complete && verification.known
	verification.unchanged = verification.known && preconditionKnown && allUnchanged
	verification.stablePartial = verification.known && preconditionKnown && !verification.complete && verification.appliedAny && partialState
	return verification
}

func projectItemIndex(items []github.Item, itemID string) int {
	for index, item := range items {
		if item.ID == itemID {
			return index
		}
	}
	return -1
}

func projectPredecessorID(items []github.Item, itemID string) (string, bool) {
	index := projectItemIndex(items, itemID)
	if index < 0 {
		return "", false
	}
	if index == 0 {
		return "", true
	}
	return items[index-1].ID, true
}

func mutationFieldState(field github.Field, item github.Item) (string, bool) {
	value, found := itemFieldValue(field, item)
	if found && !value.Available {
		return "", false
	}
	if !found {
		return "<unset>", true
	}
	encoded, _ := json.Marshal(struct {
		Value, Option, Iteration string
		Options                  []string
	}{value.Value, value.OptionID, value.IterationID, optionIDs(value.Options)})
	return string(encoded), true
}

func mutationPlanObservation(plan boardMutationPlan, items []github.Item) (string, bool) {
	var observation strings.Builder
	if plan.hasField {
		index := projectItemIndex(items, plan.intent.itemID)
		if index < 0 {
			return "", false
		}
		value, known := mutationFieldState(plan.field, items[index])
		if !known {
			return "", false
		}
		observation.WriteString("field=")
		observation.WriteString(value)
	}
	if plan.hasPosition {
		predecessor, known := projectPredecessorID(items, plan.intent.itemID)
		if !known {
			return "", false
		}
		observation.WriteString(";predecessor=")
		if predecessor == "" {
			observation.WriteString("<top>")
		} else {
			observation.WriteString(predecessor)
		}
	}
	return observation.String(), true
}

func mutationFieldSatisfied(plan boardMutationPlan, item github.Item) (bool, bool) {
	value, found := itemFieldValue(plan.field, item)
	if found && !value.Available {
		return false, false
	}
	if plan.clearField {
		return !found || (value.Value == "" && value.OptionID == "" && value.IterationID == "" && len(value.Options) == 0), true
	}
	if !found {
		return false, true
	}
	if plan.fieldValue.SingleSelectOptionID != nil {
		return value.OptionID == *plan.fieldValue.SingleSelectOptionID, true
	}
	if plan.fieldValue.IterationID != nil {
		return value.IterationID == *plan.fieldValue.IterationID, true
	}
	if plan.fieldValue.Text != nil {
		return value.Value == *plan.fieldValue.Text, true
	}
	if plan.fieldValue.Date != nil {
		return value.Value == *plan.fieldValue.Date, true
	}
	if plan.fieldValue.Number != nil {
		number, err := strconv.ParseFloat(value.Value, 64)
		return err == nil && number == *plan.fieldValue.Number, err == nil
	}
	if plan.fieldValue.MultiSelectOptionIDs != nil {
		actual := map[string]bool{}
		for _, option := range value.Options {
			actual[option.ID] = true
		}
		expected := map[string]bool{}
		for _, id := range plan.fieldValue.MultiSelectOptionIDs {
			expected[id] = true
		}
		return reflect.DeepEqual(actual, expected), true
	}
	return false, false
}

func mutationPositionSatisfied(plan boardMutationPlan, itemIndex int, items []github.Item) (bool, bool) {
	if plan.positionAfter == nil {
		return itemIndex == 0, true
	}
	anchorIndex := -1
	for index, item := range items {
		if item.ID == *plan.positionAfter {
			anchorIndex = index
			break
		}
	}
	if anchorIndex < 0 {
		return false, false
	}
	return itemIndex == anchorIndex+1, true
}
