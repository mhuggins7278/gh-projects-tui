package ui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type boardViewportState struct {
	boardLane    int
	boardCard    int
	boardFocusID string
}

type boardLane struct {
	Key     string
	Name    string
	RowKey  string
	RowName string
	Items   []github.Item
	Loading bool
}

type laneDefinition struct {
	key  string
	name string
}

var itemsLoadingFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func (m Model) boardLanes() []boardLane {
	return m.viewProjection().lanes
}

func (m Model) boardItems() []github.Item {
	return m.viewProjection().items
}

func (m Model) filteredBoardItems() []github.Item {
	items := m.items
	if strings.TrimSpace(m.filter) == "" {
		return sortedItemsForView(m.view, items)
	}
	filtered := make([]github.Item, 0, len(items))
	for _, item := range items {
		if itemMatchesBoardSearch(item, m.filter) {
			filtered = append(filtered, item)
		}
	}
	return sortedItemsForView(m.view, filtered)
}

func itemMatchesBoardSearch(item github.Item, query string) bool {
	query = strings.TrimSpace(query)
	if query == "" {
		return true
	}
	var searchText strings.Builder
	if item.Content != nil {
		fmt.Fprintf(&searchText, "%s %s %d %s %s %s ", item.Content.Kind, item.Content.Title, item.Content.Number, item.Content.Repository, item.Content.State, item.Content.URL)
	}
	for _, value := range item.FieldValues {
		searchText.WriteString(value.FieldName)
		searchText.WriteByte(' ')
		searchText.WriteString(value.Value)
		searchText.WriteByte(' ')
		if !value.Available {
			searchText.WriteString("unavailable ")
		}
	}
	return matchesFilter(searchText.String(), query)
}

func (m Model) itemsLoadingSpinner() string {
	return itemsLoadingFrames[m.itemsLoadFrame%len(itemsLoadingFrames)]
}

type itemSortValue struct {
	present bool
	number  float64
	text    string
	byText  bool
}

func sortedItemsForView(view *github.View, items []github.Item) []github.Item {
	ordered := append([]github.Item(nil), items...)
	if len(items) < 2 || view == nil || positionOnly(view) || !sortFieldsSupported(view) {
		return ordered
	}
	// Keep expensive field extraction and normalization outside the comparator.
	type sortRow struct {
		index  int
		values []itemSortValue
	}
	rows := make([]sortRow, len(items))
	values := make([]itemSortValue, len(items)*len(view.SortByFields))
	descending := make([]bool, len(view.SortByFields))
	for f, field := range view.SortByFields {
		descending[f] = strings.EqualFold(field.Direction, "DESC")
	}
	for i, item := range items {
		rows[i] = sortRow{index: i, values: values[i*len(view.SortByFields) : (i+1)*len(view.SortByFields)]}
		for f, field := range view.SortByFields {
			value := itemSortValueFor(field.Field, item)
			value.text = strings.ToLower(value.text)
			rows[i].values[f] = value
		}
	}
	sort.SliceStable(rows, func(left, right int) bool {
		for f := range view.SortByFields {
			comparison := compareNormalizedSortValues(rows[left].values[f], rows[right].values[f], descending[f])
			if comparison != 0 {
				return comparison < 0
			}
		}
		return false
	})
	for i, row := range rows {
		ordered[i] = items[row.index]
	}
	return ordered
}

func sortFieldsSupported(view *github.View) bool {
	if view == nil {
		return true
	}
	for _, sortField := range view.SortByFields {
		if !supportedSortDirection(sortField.Direction) || !supportedSortField(sortField.Field) {
			return false
		}
	}
	return true
}

func compareNormalizedSortValues(leftValue, rightValue itemSortValue, descending bool) int {
	if !leftValue.present && !rightValue.present {
		return 0
	}
	// GitHub keeps unset values together after populated values in a board
	// sort; stable sorting preserves their existing project-position order.
	if !leftValue.present {
		return 1
	}
	if !rightValue.present {
		return -1
	}
	comparison := 0
	if leftValue.byText || rightValue.byText {
		comparison = strings.Compare(leftValue.text, rightValue.text)
	} else if leftValue.number < rightValue.number {
		comparison = -1
	} else if leftValue.number > rightValue.number {
		comparison = 1
	}
	if descending {
		return -comparison
	}
	return comparison
}

func itemSortValueFor(field github.Field, item github.Item) itemSortValue {
	if field.Name == "Title" || strings.EqualFold(field.DataType, "TITLE") {
		if item.Content == nil || strings.TrimSpace(item.Content.Title) == "" {
			return itemSortValue{}
		}
		return itemSortValue{present: true, text: item.Content.Title, byText: true}
	}
	if strings.EqualFold(field.DataType, "POSITION") {
		return itemSortValue{}
	}
	value, ok := itemFieldValue(field, item)
	if !ok || !value.Available || (value.Value == "" && value.OptionID == "" && value.IterationID == "") {
		return itemSortValue{}
	}

	if strings.EqualFold(field.DataType, "SINGLE_SELECT") {
		for index, option := range field.Options {
			if option.ID == value.OptionID {
				return itemSortValue{present: true, number: float64(index)}
			}
		}
	}
	if strings.EqualFold(field.DataType, "ITERATION") {
		for _, iteration := range field.Iterations {
			if iteration.ID == value.IterationID {
				return itemSortValue{present: true, text: iteration.StartDate, byText: true}
			}
		}
		return itemSortValue{}
	}
	if strings.EqualFold(field.DataType, "NUMBER") {
		if number, err := strconv.ParseFloat(value.Value, 64); err == nil {
			return itemSortValue{present: true, number: number}
		}
	}
	return itemSortValue{present: true, text: value.Value, byText: true}
}

func (m Model) selectedBoardItem() (github.Item, bool) {
	lanes := m.boardLanes()
	if m.boardLane < 0 || m.boardLane >= len(lanes) {
		return github.Item{}, false
	}
	items := lanes[m.boardLane].Items
	if m.boardCard < 0 || m.boardCard >= len(items) {
		return github.Item{}, false
	}
	return items[m.boardCard], true
}

func boardGroupField(view *github.View) (github.Field, string, bool) {
	if view == nil {
		return github.Field{}, "", false
	}
	if len(view.GroupByFields) > 0 {
		return view.GroupByFields[0], "column", true
	}
	if len(view.VerticalGroupBy) > 0 {
		return view.VerticalGroupBy[0], "vertical", true
	}
	return github.Field{}, "", false
}

func boardCombinedFields(view *github.View) (github.Field, github.Field, bool) {
	if view == nil || len(view.GroupByFields) != 1 || len(view.VerticalGroupBy) != 1 {
		return github.Field{}, github.Field{}, false
	}
	return view.GroupByFields[0], view.VerticalGroupBy[0], true
}

func lanesForView(view *github.View, items []github.Item) []boardLane {
	if view == nil {
		return nil
	}
	if columnField, verticalField, combined := boardCombinedFields(view); combined {
		return hideExcludedStatusLanes(view, combinedLanesForView(columnField, verticalField, items))
	}
	field, _, hasGroup := boardGroupField(view)
	if !hasGroup {
		return []boardLane{{Key: "all", Name: "All items", Items: append([]github.Item(nil), items...)}}
	}

	definitions, supported := laneDefinitions(field)
	lanes := make([]boardLane, 0, len(definitions)+1)
	indexes := make(map[string]int, len(definitions))
	for _, definition := range definitions {
		indexes[definition.key] = len(lanes)
		lanes = append(lanes, boardLane{Key: definition.key, Name: definition.name})
	}
	if !supported {
		return []boardLane{{Key: "all", Name: "All items", Items: append([]github.Item(nil), items...)}}
	}

	for _, item := range items {
		assigned := map[int]bool{}
		for _, key := range itemGroupKeys(field, item) {
			index, ok := indexes[key]
			if !ok {
				if index, ok = indexes["other"]; !ok {
					index = len(lanes)
					indexes["other"] = index
					lanes = append(lanes, boardLane{Key: "other", Name: "Other"})
				}
			}
			if !assigned[index] {
				lanes[index].Items = append(lanes[index].Items, item)
				assigned[index] = true
			}
		}
	}
	return hideExcludedStatusLanes(view, withoutEmptyNoStatusLanes(lanes))
}

// hideExcludedStatusLanes applies unambiguous Status inclusion/exclusion terms
// to empty board lanes. GitHub remains authoritative for item membership.
func hideExcludedStatusLanes(view *github.View, lanes []boardLane) []boardLane {
	if view.Layout != github.BoardLayout || len(lanes) == 0 {
		return lanes
	}
	column, row, combined := boardCombinedFields(view)
	if !combined {
		column, _, _ = boardGroupField(view)
	}
	statusColumn := isSingleSelectField(column) && strings.EqualFold(column.Name, "Status")
	statusRow := combined && isSingleSelectField(row) && strings.EqualFold(row.Name, "Status")
	if !statusColumn && !statusRow {
		return lanes
	}
	status := column
	if statusRow {
		status = row
	}
	excluded := excludedStatusValues(view.Filter, status.Options)
	if len(excluded) == 0 {
		return lanes
	}
	populatedColumns, populatedRows := map[string]bool{}, map[string]bool{}
	for _, lane := range lanes {
		if len(lane.Items) > 0 {
			populatedColumns[strings.ToLower(lane.Name)] = true
			populatedRows[strings.ToLower(lane.RowName)] = true
		}
	}
	visible := make([]boardLane, 0, len(lanes))
	for _, lane := range lanes {
		columnKey := lane.Key
		if combined {
			_, columnKey, _ = strings.Cut(lane.Key, "\x00")
		}
		columnName, rowName := strings.ToLower(lane.Name), strings.ToLower(lane.RowName)
		if statusColumn && strings.HasPrefix(columnKey, "option:") && excluded[columnName] && !populatedColumns[columnName] {
			continue
		}
		if statusRow && strings.HasPrefix(lane.RowKey, "option:") && excluded[rowName] && !populatedRows[rowName] {
			continue
		}
		visible = append(visible, lane)
	}
	return visible
}

// The filter language is server-owned. Only interpret simple conjunctions;
// expressions with grouping, OR, or NOT may legitimately retain an excluded
// value. Positive values must match known options, not server-owned expressions.
func excludedStatusValues(filter string, options []github.FieldOption) map[string]bool {
	var tokens []string
	var token strings.Builder
	quoted, escaped := false, false
	for _, r := range filter {
		if escaped {
			token.WriteRune(r)
			escaped = false
			continue
		}
		if quoted && r == '\\' {
			token.WriteRune(r)
			escaped = true
			continue
		}
		if r == '"' {
			quoted = !quoted
			token.WriteRune(r)
			continue
		}
		if !quoted {
			if r == '(' || r == ')' || r == '|' {
				return nil
			}
			if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
				if token.Len() > 0 {
					tokens = append(tokens, token.String())
					token.Reset()
				}
				continue
			}
		}
		token.WriteRune(r)
	}
	if quoted || escaped {
		return nil
	}
	if token.Len() > 0 {
		tokens = append(tokens, token.String())
	}
	excluded := map[string]bool{}
	var included []map[string]bool
	known := make(map[string]bool, len(options))
	for _, option := range options {
		known[strings.ToLower(option.Name)] = true
	}
	for _, term := range tokens {
		if strings.EqualFold(term, "OR") || strings.EqualFold(term, "NOT") {
			return nil
		}
		key, values, ok := strings.Cut(term, ":")
		positive := strings.EqualFold(key, "status")
		if !ok || (!positive && !strings.EqualFold(key, "-status")) {
			continue
		}
		var part strings.Builder
		quoted, escaped = false, false
		parts := []string{}
		for _, r := range values {
			if escaped {
				part.WriteRune(r)
				escaped = false
				continue
			}
			if quoted && r == '\\' {
				part.WriteRune(r)
				escaped = true
				continue
			}
			if r == '"' {
				quoted = !quoted
			}
			if r == ',' && !quoted {
				parts = append(parts, part.String())
				part.Reset()
				continue
			}
			part.WriteRune(r)
		}
		parts = append(parts, part.String())
		termValues := map[string]bool{}
		for _, value := range parts {
			if strings.HasPrefix(value, `"`) {
				unquoted, err := strconv.Unquote(value)
				if err != nil {
					return nil
				}
				value = unquoted
			} else if strings.Contains(value, `"`) {
				return nil
			}
			if value == "" {
				return nil
			}
			value = strings.ToLower(value)
			if positive && !known[value] {
				return nil
			}
			termValues[value] = true
		}
		if positive {
			included = append(included, termValues)
		} else {
			for value := range termValues {
				excluded[value] = true
			}
		}
	}
	for value := range known {
		for _, values := range included {
			if !values[value] {
				excluded[value] = true
				break
			}
		}
	}
	return excluded
}

func combinedLanesForView(columnField, verticalField github.Field, items []github.Item) []boardLane {
	columns, columnsSupported := laneDefinitions(columnField)
	rows, rowsSupported := laneDefinitions(verticalField)
	if !columnsSupported || !rowsSupported {
		return []boardLane{{Key: "all", Name: "All items", Items: append([]github.Item(nil), items...)}}
	}

	columnKeys := make(map[string]bool, len(columns))
	rowKeys := make(map[string]bool, len(rows))
	needsOtherColumn := false
	needsOtherRow := false
	for _, item := range items {
		for _, key := range itemGroupKeys(columnField, item) {
			if !containsLaneKey(columns, key) {
				needsOtherColumn = true
			}
		}
		for _, key := range itemGroupKeys(verticalField, item) {
			if !containsLaneKey(rows, key) {
				needsOtherRow = true
			}
		}
	}
	if needsOtherColumn {
		columns = append(columns, laneDefinition{key: "other", name: "Other"})
	}
	if needsOtherRow {
		rows = append(rows, laneDefinition{key: "other", name: "Other"})
	}

	lanes := make([]boardLane, 0, len(columns)*len(rows))
	indexes := make(map[string]int, len(columns)*len(rows))
	for _, row := range rows {
		rowKeys[row.key] = true
		for _, column := range columns {
			columnKeys[column.key] = true
			key := combinedLaneKey(row.key, column.key)
			indexes[key] = len(lanes)
			lanes = append(lanes, boardLane{
				Key:     key,
				Name:    column.name,
				RowKey:  row.key,
				RowName: row.name,
			})
		}
	}

	for _, item := range items {
		assigned := map[int]bool{}
		for _, columnKey := range itemGroupKeys(columnField, item) {
			if !columnKeys[columnKey] {
				columnKey = "other"
			}
			for _, rowKey := range itemGroupKeys(verticalField, item) {
				if !rowKeys[rowKey] {
					rowKey = "other"
				}
				if index, ok := indexes[combinedLaneKey(rowKey, columnKey)]; ok && !assigned[index] {
					lanes[index].Items = append(lanes[index].Items, item)
					assigned[index] = true
				}
			}
		}
	}
	return withoutEmptyNoStatusLanes(lanes)
}

func withoutEmptyNoStatusLanes(lanes []boardLane) []boardLane {
	if len(lanes) == 0 {
		return lanes
	}
	if lanes[0].RowKey == "" {
		filtered := lanes[:0]
		for _, lane := range lanes {
			if lane.Key == "no-value" && lane.Name == "No Status" && len(lane.Items) == 0 {
				continue
			}
			filtered = append(filtered, lane)
		}
		return filtered
	}

	hasNoStatusRow, hasNoStatusColumn := false, false
	for _, lane := range lanes {
		if lane.RowKey == "no-value" && lane.RowName == "No Status" && len(lane.Items) > 0 {
			hasNoStatusRow = true
		}
		_, columnKey, ok := strings.Cut(lane.Key, "\x00")
		if ok && columnKey == "no-value" && lane.Name == "No Status" && len(lane.Items) > 0 {
			hasNoStatusColumn = true
		}
	}

	filtered := lanes[:0]
	for _, lane := range lanes {
		if lane.RowKey == "no-value" && lane.RowName == "No Status" && !hasNoStatusRow {
			continue
		}
		_, columnKey, ok := strings.Cut(lane.Key, "\x00")
		if ok && columnKey == "no-value" && lane.Name == "No Status" && !hasNoStatusColumn {
			continue
		}
		filtered = append(filtered, lane)
	}
	return filtered
}

func containsLaneKey(definitions []laneDefinition, key string) bool {
	for _, definition := range definitions {
		if definition.key == key {
			return true
		}
	}
	return false
}

func combinedLaneKey(rowKey, columnKey string) string {
	return rowKey + "\x00" + columnKey
}

func laneDefinitions(field github.Field) ([]laneDefinition, bool) {
	switch {
	case isSingleSelectField(field), isMultiSelectField(field):
		definitions := []laneDefinition{{key: "no-value", name: noValueLaneName(field)}}
		for _, option := range field.Options {
			definitions = append(definitions, laneDefinition{key: "option:" + option.ID, name: option.Name})
		}
		return definitions, true
	case field.Kind == "ProjectV2IterationField" || field.DataType == "ITERATION":
		definitions := []laneDefinition{{key: "no-value", name: noValueLaneName(field)}}
		for _, iteration := range field.Iterations {
			definitions = append(definitions, laneDefinition{key: "iteration:" + iteration.ID, name: iteration.Title})
		}
		return definitions, true
	default:
		return nil, false
	}
}

func noValueLaneName(field github.Field) string {
	if strings.EqualFold(field.Name, "Status") {
		return "No Status"
	}
	return "No value"
}

// Multi-select membership uses identities, never comma-splitting display names.
// An item can appear once in each selected option's group.
func itemGroupKeys(field github.Field, item github.Item) []string {
	if !isMultiSelectField(field) {
		key, _ := itemGroupKey(field, item)
		return []string{key}
	}
	value, ok := itemFieldValue(field, item)
	if !ok || !value.Available {
		return []string{"no-value"}
	}
	keys := []string{}
	seen := map[string]bool{}
	for _, option := range value.Options {
		if option.ID != "" && !seen[option.ID] {
			keys = append(keys, "option:"+option.ID)
			seen[option.ID] = true
		}
	}
	if len(keys) == 0 {
		if value.Value != "" {
			return []string{"other"}
		}
		return []string{"no-value"}
	}
	return keys
}

func itemGroupKey(field github.Field, item github.Item) (string, string) {
	value, ok := itemFieldValue(field, item)
	if !ok || !value.Available {
		return "no-value", ""
	}
	if field.Kind == "ProjectV2IterationField" || field.DataType == "ITERATION" {
		if value.IterationID == "" {
			return "no-value", value.Value
		}
		return "iteration:" + value.IterationID, value.Value
	}
	if value.OptionID == "" {
		if value.Value == "" {
			return "no-value", ""
		}
		return "value:" + value.Value, value.Value
	}
	return "option:" + value.OptionID, value.Value
}

func itemFieldValue(field github.Field, item github.Item) (github.FieldValue, bool) {
	for _, value := range item.FieldValues {
		if value.FieldID == field.ID || (field.ID == "" && value.FieldName == field.Name) {
			return value, true
		}
	}
	return github.FieldValue{}, false
}

func (m Model) boardMutationUnavailable() string {
	if m.commentSave != nil {
		return "Wait for the comment to finish sending"
	}
	if m.isTimeline() {
		return "Timelines are read-only"
	}
	if m.issueActionPending != nil {
		return "Reconcile the pending issue action before changing project items"
	}
	if m.view == nil {
		return "Mutations require a loaded board view"
	}
	if m.mutationSession != nil {
		session := m.mutationSession
		if m.selectedOwner == nil || m.selectedProject == nil || !sameMutationProject(session, *m.selectedOwner, m.selectedProject.Number) || session.projectID != m.view.ProjectID || session.view.Number != m.view.Number {
			return "A save from another project or view is still being reconciled"
		}
		if session.blocked {
			return "A previous save has an unknown outcome; press r to reconcile before making another change"
		}
	}
	if m.loadingDetail {
		return "Wait for the view metadata to finish refreshing"
	}
	if !m.view.ViewerCanUpdate {
		return "This project is read-only"
	}
	if m.view.ProjectID == "" {
		return "Project identity is unavailable; refresh the view"
	}
	if m.itemsLoading {
		return "Wait for the board to finish loading"
	}
	if m.itemsErr != nil {
		return "Refresh before mutating an incomplete board"
	}
	if m.filtering || strings.TrimSpace(m.filter) != "" {
		if m.isTable() {
			return "Clear local search before changing project items"
		}
		return "Clear local search before mutating the board"
	}
	if m.tableAction != nil {
		return "Finish or reconcile the project item action first"
	}
	if m.view.Layout == github.TableLayout && len(m.view.GroupByFields) == 0 && len(m.view.VerticalGroupBy) == 0 {
		if _, ok := m.source.(ItemMutationSource); !ok {
			return "Mutations are unavailable for this client"
		}
		if _, ok := m.source.(ItemsSource); !ok {
			return "Mutations require project readback, which is unavailable for this client"
		}
		return ""
	}
	if len(m.view.GroupByFields) > 1 || len(m.view.VerticalGroupBy) > 1 {
		return "Mutations require one grouping field"
	}
	if columnField, verticalField, combined := boardCombinedFields(m.view); combined {
		if !writableMutationGroupingField(columnField) || !writableMutationGroupingField(verticalField) {
			return "Combined swimlane moves require single-select or iteration fields on both axes"
		}
	} else {
		field, grouped := mutationGroupingField(m.view)
		if !grouped {
			return "Mutations require one grouping field"
		}
		if !writableMutationGroupingField(field) {
			return "This grouping field cannot be mutated yet"
		}
	}
	if _, ok := m.source.(ItemMutationSource); !ok {
		return "Mutations are unavailable for this client"
	}
	if _, ok := m.source.(ItemsSource); !ok {
		return "Mutations require project readback, which is unavailable for this client"
	}
	return ""
}

func writableMutationGroupingField(field github.Field) bool {
	return isSingleSelectField(field) || isIterationField(field)
}

func mutationGroupingField(view *github.View) (github.Field, bool) {
	if view == nil {
		return github.Field{}, false
	}
	if len(view.GroupByFields) == 1 && len(view.VerticalGroupBy) == 0 {
		return view.GroupByFields[0], true
	}
	if len(view.GroupByFields) == 1 && len(view.VerticalGroupBy) == 1 {
		return view.GroupByFields[0], true
	}
	if len(view.GroupByFields) == 0 && len(view.VerticalGroupBy) == 1 {
		return view.VerticalGroupBy[0], true
	}
	return github.Field{}, false
}

func fieldValueInputForLane(field github.Field, lane boardLane) (github.FieldValueInput, bool, error) {
	if lane.Key == "no-value" {
		return github.FieldValueInput{}, true, nil
	}
	if isSingleSelectField(field) && strings.HasPrefix(lane.Key, "option:") {
		optionID := strings.TrimPrefix(lane.Key, "option:")
		if optionID == "" {
			return github.FieldValueInput{}, false, fmt.Errorf("destination lane has no option ID")
		}
		return github.FieldValueInput{SingleSelectOptionID: &optionID}, false, nil
	}
	if isIterationField(field) && strings.HasPrefix(lane.Key, "iteration:") {
		iterationID := strings.TrimPrefix(lane.Key, "iteration:")
		if iterationID == "" {
			return github.FieldValueInput{}, false, fmt.Errorf("destination lane has no iteration ID")
		}
		return github.FieldValueInput{IterationID: &iterationID}, false, nil
	}
	return github.FieldValueInput{}, false, fmt.Errorf("destination lane is not a writable value")
}

func adjacentBoardLaneIndex(lanes []boardLane, current, delta int, view *github.View) (int, bool) {
	if current < 0 || current >= len(lanes) {
		return 0, false
	}
	if _, _, combined := boardCombinedFields(view); !combined {
		target := current + delta
		return target, target >= 0 && target < len(lanes)
	}
	rowKey := lanes[current].RowKey
	rowLanes := make([]int, 0)
	currentColumn := -1
	for laneIndex, lane := range lanes {
		if lane.RowKey != rowKey {
			continue
		}
		if laneIndex == current {
			currentColumn = len(rowLanes)
		}
		rowLanes = append(rowLanes, laneIndex)
	}
	targetColumn := currentColumn + delta
	if currentColumn < 0 || targetColumn < 0 || targetColumn >= len(rowLanes) {
		return 0, false
	}
	return rowLanes[targetColumn], true
}

func laneColumnKey(lane boardLane, combined bool) string {
	if !combined {
		return lane.Key
	}
	_, columnKey, ok := strings.Cut(lane.Key, "\x00")
	if !ok {
		return lane.Key
	}
	return columnKey
}

func (m *Model) moveBoardLaneMutation(delta int) tea.Cmd {
	if reason := m.boardMutationUnavailable(); reason != "" {
		m.status = reason
		return nil
	}
	lanes := m.boardLanes()
	if m.boardLane < 0 || m.boardLane >= len(lanes) {
		m.status = "No card lane is selected"
		return nil
	}
	target, ok := adjacentBoardLaneIndex(lanes, m.boardLane, delta, m.view)
	if !ok {
		m.status = "No destination lane in that direction"
		return nil
	}
	item, ok := m.selectedBoardItem()
	if !ok {
		m.status = "No card is selected"
		return nil
	}
	destination := ""
	if m.view.Layout == github.BoardLayout {
		_, _, combined := boardCombinedFields(m.view)
		destination = laneColumnKey(lanes[target], combined)
	}
	return m.enqueueBoardMutation(boardMutationIntent{
		destination: destination,
		kind:        boardMutationMoveLane,
		itemID:      item.ID,
		direction:   delta,
		description: "Move card",
	})
}

func (m *Model) reorderBoardItem(delta int) tea.Cmd {
	if reason := m.boardMutationUnavailable(); reason != "" {
		m.status = reason
		return nil
	}
	if _, _, combined := boardCombinedFields(m.view); combined {
		m.status = "Manual reorder is disabled for combined swimlane views"
		return nil
	}
	if !positionOnly(m.view) {
		m.status = "Manual reorder is disabled when the view has a saved field sort"
		return nil
	}
	lanes := m.boardLanes()
	if m.boardLane < 0 || m.boardLane >= len(lanes) {
		m.status = "No card lane is selected"
		return nil
	}
	lane := lanes[m.boardLane]
	if m.boardCard < 0 || m.boardCard >= len(lane.Items) {
		m.status = "No card is selected"
		return nil
	}
	if target := m.boardCard + delta; target < 0 || target >= len(lane.Items) {
		m.status = "No card in that direction"
		if m.isTable() {
			m.status = "No row in that direction"
		}
		return nil
	}
	item := lane.Items[m.boardCard]
	description := "Reorder card"
	if m.isTable() {
		description = "Reorder table row"
	}
	return m.enqueueBoardMutation(boardMutationIntent{
		kind:        boardMutationReorder,
		itemID:      item.ID,
		direction:   delta,
		description: description,
	})
}

func replaceFieldValue(values []github.FieldValue, field github.Field, input github.FieldValueInput) []github.FieldValue {
	updated := github.FieldValue{FieldID: field.ID, FieldName: field.Name, Available: true}
	if input.Text != nil {
		updated.Value = *input.Text
	}
	if input.Date != nil {
		updated.Value = *input.Date
	}
	if input.Number != nil {
		updated.Value = strconv.FormatFloat(*input.Number, 'f', -1, 64)
	}
	if input.MultiSelectOptionIDs != nil {
		names := []string{}
		for _, id := range input.MultiSelectOptionIDs {
			for _, option := range field.Options {
				if option.ID == id {
					updated.Options = append(updated.Options, option)
					names = append(names, option.Name)
					break
				}
			}
		}
		updated.Value = strings.Join(names, ", ")
	}

	if input.SingleSelectOptionID != nil {
		updated.OptionID = *input.SingleSelectOptionID
		for _, option := range field.Options {
			if option.ID == updated.OptionID {
				updated.Value = option.Name
				break
			}
		}
	}
	if input.IterationID != nil {
		updated.IterationID = *input.IterationID
		for _, iteration := range field.Iterations {
			if iteration.ID == updated.IterationID {
				updated.Value = iteration.Title
				break
			}
		}
	}
	for index, value := range values {
		if !matchesField(value, field) {
			continue
		}
		updated.Kind = value.Kind
		values[index] = updated
		return values
	}
	return append(values, updated)
}

func removeFieldValue(values []github.FieldValue, field github.Field) []github.FieldValue {
	filtered := values[:0]
	for _, value := range values {
		if !matchesField(value, field) {
			filtered = append(filtered, value)
		}
	}
	return filtered
}

func matchesField(value github.FieldValue, field github.Field) bool {
	if field.ID != "" {
		return value.FieldID == field.ID
	}
	return value.FieldName == field.Name
}

func moveItemAfter(items []github.Item, itemID, afterID string) []github.Item {
	if itemID == "" || afterID == "" || itemID == afterID {
		return items
	}
	itemIndex := -1
	for index, item := range items {
		if item.ID == itemID {
			itemIndex = index
			break
		}
	}
	if itemIndex < 0 {
		return items
	}
	item := items[itemIndex]
	without := append(append([]github.Item(nil), items[:itemIndex]...), items[itemIndex+1:]...)
	anchorIndex := -1
	for index, candidate := range without {
		if candidate.ID == afterID {
			anchorIndex = index
			break
		}
	}
	if anchorIndex < 0 {
		return items
	}
	result := make([]github.Item, 0, len(items))
	result = append(result, without[:anchorIndex+1]...)
	result = append(result, item)
	result = append(result, without[anchorIndex+1:]...)
	return result
}

func moveItemToTop(items []github.Item, itemID string) []github.Item {
	itemIndex := -1
	for index, item := range items {
		if item.ID == itemID {
			itemIndex = index
			break
		}
	}
	if itemIndex <= 0 {
		return items
	}
	item := items[itemIndex]
	result := make([]github.Item, 0, len(items))
	result = append(result, item)
	result = append(result, items[:itemIndex]...)
	result = append(result, items[itemIndex+1:]...)
	return result
}

func (m *Model) clampBoardCursor() {
	lanes := m.boardLanes()
	if len(lanes) == 0 {
		m.boardLane = 0
		m.boardCard = 0
		return
	}
	if m.boardFocusID != "" {
		if m.boardLane >= 0 && m.boardLane < len(lanes) {
			for cardIndex, item := range lanes[m.boardLane].Items {
				if item.ID == m.boardFocusID {
					m.boardCard = cardIndex
					return
				}
			}
		}
		for laneIndex, lane := range lanes {
			for cardIndex, item := range lane.Items {
				if item.ID == m.boardFocusID {
					m.boardLane = laneIndex
					m.boardCard = cardIndex
					return
				}
			}
		}
	}
	if m.boardLane >= len(lanes) {
		m.boardLane = len(lanes) - 1
	}
	if m.boardLane < 0 {
		m.boardLane = 0
	}
	if len(lanes[m.boardLane].Items) == 0 {
		for laneIndex, lane := range lanes {
			if len(lane.Items) > 0 {
				m.boardLane = laneIndex
				m.boardCard = 0
				m.boardFocusID = lane.Items[0].ID
				return
			}
		}
		m.boardCard = 0
		return
	}
	if m.boardCard >= len(lanes[m.boardLane].Items) {
		m.boardCard = len(lanes[m.boardLane].Items) - 1
	}
	if m.boardCard < 0 {
		m.boardCard = 0
	}
	if item := lanes[m.boardLane].Items[m.boardCard]; item.ID != "" {
		m.boardFocusID = item.ID
	}
}

func (m *Model) rememberBoardFocus() {
	if item, ok := m.selectedBoardItem(); ok && item.ID != "" {
		m.boardFocusID = item.ID
	}
}

func (m *Model) moveBoardLane(delta int) {
	m.refreshFocusID = ""
	lanes := m.boardLanes()
	if len(lanes) == 0 {
		return
	}
	m.boardLane += delta
	if m.boardLane < 0 {
		m.boardLane = 0
	}
	if m.boardLane >= len(lanes) {
		m.boardLane = len(lanes) - 1
	}
	m.boardCard = 0
	if len(lanes[m.boardLane].Items) > 0 {
		if id := lanes[m.boardLane].Items[m.boardCard].ID; id != "" {
			m.boardFocusID = id
		}
	} else {
		m.boardFocusID = ""
	}
}

func (m *Model) moveBoardCard(delta int) {
	m.refreshFocusID = ""
	lanes := m.boardLanes()
	if m.boardLane < 0 || m.boardLane >= len(lanes) || len(lanes[m.boardLane].Items) == 0 {
		return
	}
	m.boardCard += delta
	if m.boardCard < 0 {
		m.boardCard = 0
	}
	if m.boardCard >= len(lanes[m.boardLane].Items) {
		m.boardCard = len(lanes[m.boardLane].Items) - 1
	}
	if id := lanes[m.boardLane].Items[m.boardCard].ID; id != "" {
		m.boardFocusID = id
	}
}

func (m Model) renderBoard(b *strings.Builder) {
	board := &strings.Builder{}
	m.renderBoardContent(board)
	if m.viewFilter != nil && m.viewFilter.preview {
		board.WriteString("\n" + statusStyle.Render("FILTER PREVIEW · not saved to GitHub"))
	}
	if m.viewFilter != nil && m.viewFilter.editing {
		panel := detailFrameStyle.Width(m.detailPanelWidth()).Render(m.renderViewFilterEditor())
		b.WriteString(renderPopover(board.String(), panel, m.frameContentWidth(), m.bodyCanvasHeight()))
		return
	}
	if !m.detailVisible && m.tableEditor != nil {
		panel := detailFrameStyle.Width(m.detailPanelWidth()).Height(min(18, m.detailPanelHeight())).Render(m.renderTableEditor())
		b.WriteString(renderPopover(board.String(), panel, m.frameContentWidth(), m.bodyCanvasHeight()))
		return
	}
	if !m.detailVisible && m.issueMetadataEditor != nil {
		panel := detailFrameStyle.Width(m.detailPanelWidth()).Height(min(18, m.detailPanelHeight())).Render(m.renderIssueMetadataEditor())
		b.WriteString(renderPopover(board.String(), panel, m.frameContentWidth(), m.bodyCanvasHeight()))
		return
	}
	if m.detailVisible {
		b.WriteString(renderPopover(board.String(), m.renderDetailPanel(), m.frameContentWidth(), m.bodyCanvasHeight()))
		return
	}
	b.WriteString(board.String())
}

func (m Model) renderBoardContent(b *strings.Builder) {
	if m.loadingDetail && m.view == nil {
		b.WriteString("Loading view...\n")
		return
	}
	if m.view == nil {
		b.WriteString("No view loaded. Press v to pick a view.\n")
		return
	}
	if m.isTimeline() {
		m.renderTimelineContent(b)
		return
	}
	if m.view.Layout == github.TableLayout {
		m.renderTableContent(b)
		return
	}

	if m.view.Filter != "" {
		b.WriteString(mutedStyle.Render("Position is project-wide; moving a card can change its relationship to hidden cards and other saved views.") + "\n")
	}
	visibleItems := m.boardItems()
	if m.filtering || strings.TrimSpace(m.filter) != "" {
		search := m.filter
		if m.filtering {
			search += "_"
		}
		fmt.Fprintf(b, "%s %s (%d matches)\n", statusStyle.Render("Search:"), search, len(visibleItems))
	}
	field, axis, hasGroup := boardGroupField(m.view)
	if hasGroup {
		label := field.Name
		if label == "" {
			label = "unknown field"
		}
		if _, supported := laneDefinitions(field); !supported {
			fmt.Fprintf(b, "%s %s (%s; display fallback; field type is not supported yet)\n", statusStyle.Render("Grouping:"), label, axis)
		}
	}
	if len(m.view.SortByFields) > 0 && !positionOnly(m.view) && !sortFieldsSupported(m.view) {
		b.WriteString(statusStyle.Render("Sort: saved field sort is not applied yet; showing project position") + "\n")
	}
	if m.itemsLoading {
		b.WriteString(statusStyle.Render(m.itemsLoadingSpinner()+" loading") + "\n")
	}

	if m.itemsErr != nil && len(m.items) == 0 && !m.itemsLoading {
		b.WriteString("\n" + errorStyle.Render("Items failed: "+m.itemsErr.Error()) + "\n")
		b.WriteString(mutedStyle.Render("Press r to retry.") + "\n")
		return
	}
	if len(m.items) == 0 && !m.itemsLoading {
		b.WriteString("\n" + mutedStyle.Render("No issues, pull requests, or drafts match this view.") + "\n")
		return
	}
	if len(visibleItems) == 0 && !m.itemsLoading {
		b.WriteString("\n" + mutedStyle.Render("No cards match the current search.") + "\n")
		return
	}

	lanes := m.boardLanes()
	grid := ""
	if len(lanes) > 0 && lanes[0].RowKey != "" && m.height > 0 {
		// Measure the actual surrounding UI rather than assuming fixed header
		// heights. Group labels, help, status, and telemetry consume real rows.
		reserved := lipgloss.Height(m.renderHeader()) + lipgloss.Height(m.renderFooter()) + bodyFrameStyle.GetVerticalFrameSize()
		reserved += lipgloss.Height(strings.TrimSuffix(b.String(), "\n")) + 3
		if m.status != "" {
			reserved += 1 + lipgloss.Height(statusStyle.Render(m.status))
		}
		if m.showHelp {
			reserved += lipgloss.Height(helpStyle.Width(m.frameContentWidth() - 2).Render(m.helpText()))
		}
		if m.showAPI && m.debug {
			reserved += lipgloss.Height(helpStyle.Width(m.frameContentWidth() - 2).Render(m.apiInspector()))
		}
		if m.itemsErr != nil {
			reserved++
		}
		grid = m.renderSwimlaneViewport(lanes, max(4, m.height-reserved))
	} else {
		grid = m.renderLaneGrid(lanes)
	}
	b.WriteString("\n" + grid + "\n")
	if m.itemsErr != nil {
		b.WriteString(errorStyle.Render("Lane loading failed: "+m.itemsErr.Error()) + "\n")
	}
}

func (m Model) renderLaneGrid(lanes []boardLane) string {
	if len(lanes) > 0 && lanes[0].RowKey != "" {
		return m.renderSwimlaneGrid(lanes)
	}
	columns, laneWidth := m.boardGrid(len(lanes))
	viewportHeight := m.boardViewportHeight()
	rowStart := 0
	rowEnd := len(lanes)
	if columns < len(lanes) {
		// Keep the active lane's row on screen on narrow terminals. h/l then
		// acts as a horizontal lane navigator without losing focus below the
		// visible viewport.
		rowStart = (m.boardLane / columns) * columns
		rowEnd = rowStart + columns
		if rowEnd > len(lanes) {
			rowEnd = len(lanes)
		}
	}
	blocks := make([]string, 0, (rowEnd-rowStart)*2-1)
	for laneIndex := rowStart; laneIndex < rowEnd; laneIndex++ {
		blocks = append(blocks, m.renderLaneColumn(lanes[laneIndex], laneIndex, laneWidth, viewportHeight))
		if laneIndex+1 < rowEnd {
			blocks = append(blocks, "  ")
		}
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, blocks...)
}

func (m Model) renderSwimlaneGrid(lanes []boardLane) string {
	return m.renderSwimlaneViewport(lanes, m.boardViewportHeight())
}

func (m Model) renderSwimlaneViewport(lanes []boardLane, viewport int) string {
	type rowRange struct{ start, end int }
	var ranges []rowRange
	activeRow := 0
	for start := 0; start < len(lanes); {
		end := start + 1
		for end < len(lanes) && lanes[end].RowKey == lanes[start].RowKey {
			end++
		}
		if m.boardLane >= start && m.boardLane < end {
			activeRow = len(ranges)
		}
		ranges = append(ranges, rowRange{start, end})
		start = end
	}
	// A lane needs room for its header, borders, and a complete selected
	// card. Reserve two lines for hidden-row indicators before dividing space.
	visibleCount := len(ranges)
	if m.height > 0 {
		visibleCount = min(visibleCount, max(1, (viewport-2)/12))
	}
	for {
		first := max(0, min(activeRow-visibleCount/2, len(ranges)-visibleCount))
		last := first + visibleCount
		rowHeight := max(1, (viewport-2)/max(1, visibleCount)-1)
		if m.height == 0 {
			rowHeight = m.swimlaneViewportHeight(visibleCount)
		}
		rowCount := visibleCount
		rows := make([]string, 0, rowCount)
		if first > 0 {
			rows = append(rows, mutedStyle.Render(fmt.Sprintf("... %d earlier swimlanes", first)))
		}
		for rowIndex := first; rowIndex < last; rowIndex++ {
			start, end := ranges[rowIndex].start, ranges[rowIndex].end

			columns, laneWidth := m.boardGrid(end - start)
			visibleStart := start
			if m.boardLane >= start && m.boardLane < end {
				visibleStart = start + ((m.boardLane-start)/columns)*columns
			}
			visibleEnd := visibleStart + columns
			if visibleEnd > end {
				visibleEnd = end
			}
			blocks := make([]string, 0, (visibleEnd-visibleStart)*2-1)
			for laneIndex := visibleStart; laneIndex < visibleEnd; laneIndex++ {
				blocks = append(blocks, m.renderLaneColumn(lanes[laneIndex], laneIndex, laneWidth, rowHeight))
				if laneIndex+1 < visibleEnd {
					blocks = append(blocks, "  ")
				}
			}
			row := lipgloss.JoinHorizontal(lipgloss.Top, blocks...)
			label := lanes[start].RowName
			if label == "" {
				label = "Unnamed swimlane"
			}
			rows = append(rows, lipgloss.JoinVertical(lipgloss.Left, statusStyle.Render(truncateText("Swimlane: "+label, m.frameContentWidth()-2)), row))
		}
		if last < len(ranges) {
			rows = append(rows, mutedStyle.Render(fmt.Sprintf("... %d more swimlanes", len(ranges)-last)))
		}
		result := lipgloss.JoinVertical(lipgloss.Left, rows...)
		if m.height <= 0 || lipgloss.Height(result) <= viewport || visibleCount <= 1 {
			return result
		}
		visibleCount--
	}
}

func (m Model) swimlaneViewportHeight(rowCount int) int {
	viewport := m.boardViewportHeight()
	if rowCount <= 1 {
		return viewport
	}
	rowHeight := (viewport - (rowCount * 2) + 1) / rowCount
	if rowHeight < 4 {
		return 4
	}
	return rowHeight
}

func (m Model) boardGrid(laneCount int) (int, int) {
	available := m.frameContentWidth() - 2
	if available < 20 {
		available = 20
	}
	columns := available / 29
	if columns < 1 {
		columns = 1
	}
	if columns > laneCount {
		columns = laneCount
	}
	if columns < 1 {
		columns = 1
	}
	totalWidth := (available - (columns-1)*2) / columns
	contentWidth := totalWidth - 4
	if contentWidth < 12 {
		contentWidth = 12
	}
	return columns, contentWidth
}

func (m Model) renderLaneColumn(lane boardLane, laneIndex, width, viewportHeight int) string {
	active := laneIndex == m.boardLane
	header := ansi.Truncate(m.renderLaneHeader(lane, laneIndex, active), max(1, width-2), "...")
	lines := []string{header}
	if len(lane.Items) == 0 {
		if lane.Loading {
			lines = append(lines, mutedStyle.Render("Loading cards..."))
		} else {
			lines = append(lines, mutedStyle.Render("No cards"))
		}
		column := laneFrameStyle(laneIndex).Width(width).Render(strings.Join(lines, "\n"))
		_, _, combined := boardCombinedFields(m.view)
		if combined && m.height > 0 && lipgloss.Height(column) > viewportHeight {
			return header
		}
		return column
	}

	start, end := m.boardWindowForLane(lane, m.boardCard, width, viewportHeight, active)
	showEarlier := start > 0
	showLater := end < len(lane.Items)
	column := m.renderLaneWindow(lane, laneIndex, width, start, end, showEarlier, showLater, active)
	for lipgloss.Height(column) > viewportHeight {
		if showLater {
			showLater = false
		} else if showEarlier {
			showEarlier = false
		} else if end-start > 1 {
			if active && m.boardCard == end-1 {
				start++
			} else {
				end--
			}
		} else {
			break
		}
		column = m.renderLaneWindow(lane, laneIndex, width, start, end, showEarlier, showLater, active)
	}
	_, _, combined := boardCombinedFields(m.view)
	if combined && m.height > 0 && lipgloss.Height(column) > viewportHeight {
		index := 0
		if active {
			index = max(0, min(m.boardCard, len(lane.Items)-1))
		}
		item := lane.Items[index]
		label := "content unavailable"
		if item.Content != nil {
			label = item.Content.Title
		}
		marker := "  "
		if active {
			marker = "> "
		}
		label = marker + truncateText(label, max(1, width-4))
		if viewportHeight < 4 {
			return titleStyle.Render(label)
		}
		return laneFrameStyle(laneIndex).Width(width).Render(header + "\n" + titleStyle.Render(label))
	}
	return column
}

func (m Model) renderLaneWindow(lane boardLane, laneIndex, width, start, end int, showEarlier, showLater, active bool) string {
	lines := []string{ansi.Truncate(m.renderLaneHeader(lane, laneIndex, active), max(1, width-2), "...")}
	if showEarlier {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("... %d earlier", start)))
	}
	for itemIndex := start; itemIndex < end; itemIndex++ {
		lines = append(lines, m.renderLaneCard(lane.Items[itemIndex], itemIndex == m.boardCard && active, width))
	}
	if showLater {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("... %d more", len(lane.Items)-end)))
	}
	return laneFrameStyle(laneIndex).Width(width).Render(strings.Join(lines, "\n"))
}

func (m Model) renderLaneHeader(lane boardLane, laneIndex int, active bool) string {
	marker := "  "
	if active {
		marker = "> "
	}
	label := fmt.Sprintf("%s[%s]", marker, lane.Name)
	if lane.Loading {
		label += "  " + m.itemsLoadingSpinner()
	} else {
		label += "  " + itemCountLabel(len(lane.Items))
	}
	return laneTitleStyle(laneIndex).Render(label)
}

func (m Model) renderLaneCard(item github.Item, selected bool, width int) string {
	cardWidth := width - 4
	if cardWidth < 8 {
		cardWidth = 8
	}
	if item.Content == nil {
		return cardStyle(selected).Width(cardWidth).Render(mutedStyle.Render("content unavailable"))
	}
	identity := contentCardIdentity(item.Content)
	icon := contentIcon(item.Content)
	iconStyle := itemKindStyle(contentKind(item.Content))
	if state := contentState(item.Content); state != "" {
		iconStyle = itemStateStyle(state)
	}
	identityWidth := cardWidth - 2
	prefix := ""
	if selected {
		prefix = "> "
	}
	identityAvailable := identityWidth - lipgloss.Width(prefix) - lipgloss.Width(icon) - 1
	if identityAvailable > 0 {
		identity = truncateText(identity, identityAvailable)
	} else {
		identity = ""
	}
	identityLine := prefix + iconStyle.Render(icon)
	if identity != "" {
		identityLine += " " + mutedStyle.Render(identity)
	}
	title := strings.TrimSpace(item.Content.Title)
	if title == "" {
		title = "(untitled)"
	}
	titleLines := wrapText(title, cardWidth-2)
	if len(titleLines) > 2 {
		titleLines = titleLines[:2]
		titleLines[1] = truncateText(titleLines[1]+"...", cardWidth-2)
	}
	lines := []string{identityLine}
	for _, line := range titleLines {
		lines = append(lines, titleStyle.Render(line))
	}
	if summary := cardFieldSummary(item, m.view); summary != "" {
		lines = append(lines, mutedStyle.Render(truncateText(summary, cardWidth-2)))
	}
	if summary := subIssueSummary(item.Content); summary != "" {
		lines = append(lines, mutedStyle.Render(truncateText(summary, cardWidth-2)))
	}
	return cardStyle(selected).Width(cardWidth).Render(strings.Join(lines, "\n"))
}

func contentCardIdentity(content *github.Content) string {
	identity := ""
	if content.Repository != "" {
		identity = content.Repository
	}
	if content.Number > 0 {
		if identity != "" {
			identity += " "
		}
		identity += fmt.Sprintf("#%d", content.Number)
	}
	if identity == "" {
		identity = contentKind(content)
	}
	return identity
}

func contentIcon(content *github.Content) string {
	switch content.Kind {
	case "Issue":
		if strings.EqualFold(content.State, "CLOSED") {
			return "✓"
		}
		return "○"
	case "PullRequest":
		if content.IsDraft {
			return "◌"
		}
		if content.Merged {
			return "↔"
		}
		if strings.EqualFold(content.State, "CLOSED") {
			return "×"
		}
		return "↗"
	case "DraftIssue":
		return "◇"
	default:
		return "•"
	}
}

func contentState(content *github.Content) string {
	if content == nil {
		return ""
	}
	if content.IsDraft {
		return "DRAFT"
	}
	if content.Merged {
		return "MERGED"
	}
	switch strings.ToUpper(content.State) {
	case "OPEN":
		return "OPEN"
	case "CLOSED":
		return "CLOSED"
	default:
		return ""
	}
}

func subIssueSummary(content *github.Content) string {
	if content == nil || content.SubIssueTotal <= 0 {
		return ""
	}
	percent := (content.SubIssueDone*100 + content.SubIssueTotal/2) / content.SubIssueTotal
	return fmt.Sprintf("Sub-issues: %d/%d (%d%%)", content.SubIssueDone, content.SubIssueTotal, percent)
}

func cardFieldSummary(item github.Item, view *github.View) string {
	if view == nil {
		return ""
	}
	parts := make([]string, 0, len(view.Fields))
	for _, field := range view.Fields {
		if strings.EqualFold(field.Name, "Title") || strings.EqualFold(field.DataType, "TITLE") {
			continue
		}
		if fieldIsBoardGrouping(view, field) {
			continue
		}
		value, ok := itemFieldValue(field, item)
		if !ok || !value.Available || strings.TrimSpace(value.Value) == "" {
			continue
		}
		name := field.Name
		if name == "" {
			name = value.FieldName
		}
		if name == "" {
			continue
		}
		parts = append(parts, name+": "+value.Value)
	}
	return strings.Join(parts, " · ")
}

func fieldIsBoardGrouping(view *github.View, field github.Field) bool {
	if view == nil {
		return false
	}
	for _, grouping := range view.GroupByFields {
		if fieldsMatch(field, grouping) {
			return true
		}
	}
	for _, grouping := range view.VerticalGroupBy {
		if fieldsMatch(field, grouping) {
			return true
		}
	}
	return false
}

func fieldsMatch(left, right github.Field) bool {
	if left.ID != "" && right.ID != "" {
		return left.ID == right.ID
	}
	return strings.EqualFold(left.Name, right.Name)
}

func positionOnly(view *github.View) bool {
	if view == nil || len(view.SortByFields) == 0 {
		return true
	}
	for _, sort := range view.SortByFields {
		if sort.Field.DataType != "POSITION" && sort.Field.Name != "Position" {
			return false
		}
	}
	return true
}

func (m Model) boardViewportHeight() int {
	if m.height <= 0 {
		return 32
	}
	reserved := 16
	if m.view != nil {
		if m.view.Filter != "" {
			reserved++
		}
		if len(m.view.SortByFields) > 0 && !positionOnly(m.view) {
			reserved++
		}
	}
	if m.showHelp {
		reserved += 5
	}
	if m.status != "" {
		reserved++
	}
	viewport := m.height - reserved
	if viewport < 8 {
		return 8
	}
	return viewport
}

func (m Model) boardWindowForLane(lane boardLane, selected, width, viewportHeight int, active bool) (int, int) {
	if len(lane.Items) == 0 {
		return 0, 0
	}
	if selected < 0 {
		selected = 0
	}
	if selected >= len(lane.Items) {
		selected = len(lane.Items) - 1
	}

	// Measure cards only as the viewport expands. A project can have thousands
	// of cards in one lane, but only a handful can be visible at once.
	heights := make(map[int]int)
	heightAt := func(index int) int {
		if height, ok := heights[index]; ok {
			return height
		}
		height := lipgloss.Height(m.renderLaneCard(lane.Items[index], false, width))
		if height < 1 {
			height = 1
		}
		heights[index] = height
		return height
	}

	// A lane frame consumes two border rows and one header row. Reserve
	// another row for each overflow marker so the selected card remains in the
	// actual terminal viewport, not just in the logical item window.
	capacity := viewportHeight - 3
	if active {
		if selected > 0 {
			capacity--
		}
		if selected < len(lane.Items)-1 {
			capacity--
		}
	} else if len(lane.Items) > 1 {
		capacity--
	}
	if capacity < 1 {
		capacity = 1
	}

	if !active {
		used := 0
		end := 0
		for end < len(lane.Items) && (end == 0 || used+heightAt(end) <= capacity) {
			used += heightAt(end)
			end++
		}
		if end == 0 {
			end = 1
		}
		return 0, end
	}

	start, end := selected, selected+1
	used := heightAt(selected)
	for start > 0 || end < len(lane.Items) {
		beforeHeight := 0
		if start > 0 {
			beforeHeight = heightAt(start - 1)
		}
		afterHeight := 0
		if end < len(lane.Items) {
			afterHeight = heightAt(end)
		}
		preferBefore := start > 0 && (end >= len(lane.Items) || selected-start <= end-selected)
		if preferBefore && used+beforeHeight <= capacity {
			start--
			used += beforeHeight
			continue
		}
		if end < len(lane.Items) && used+afterHeight <= capacity {
			end++
			used += afterHeight
			continue
		}
		if start > 0 && used+beforeHeight <= capacity {
			start--
			used += beforeHeight
			continue
		}
		break
	}
	return start, end
}

func contentKind(content *github.Content) string {
	switch content.Kind {
	case "Issue":
		return "Issue"
	case "PullRequest":
		return "PR"
	case "DraftIssue":
		return "Draft"
	default:
		if content.Kind == "" {
			return "Item"
		}
		return content.Kind
	}
}
