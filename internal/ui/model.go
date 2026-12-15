package ui

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/lipgloss"
	"github.com/mhuggins7278/gh-projects-tui/internal/config"
	"github.com/mhuggins7278/gh-projects-tui/internal/github"
)

type DiscoverySource interface {
	Discover(context.Context) (github.Discovery, error)
}

type DirectOwnerSource interface {
	ResolveOwner(context.Context, string) (github.Owner, []github.Project, error)
}

type OwnerProjectsSource interface {
	OwnerProjects(context.Context, github.Owner) ([]github.Project, error)
}

type ViewSource interface {
	OpenView(context.Context, github.Owner, int, int) (github.View, error)
}

type ViewsSource interface {
	ListViews(context.Context, github.Owner, int) ([]github.ViewSummary, error)
}

type ItemsSource interface {
	PageItems(context.Context, github.Owner, int, string, string) (github.ItemsPage, error)
}

type BoardItemsSource interface {
	PageBoardItems(context.Context, github.Owner, int, string, string, []github.Field) (github.ItemsPage, error)
}

type BoardItemsReadSource interface {
	OpenBoardItems(context.Context, github.Owner, int, string, []github.Field) github.BoardItemsReader
}

type ItemDetailSource interface {
	LoadItemDetail(context.Context, github.Owner, int, string) (github.ItemDetail, error)
}

type ItemMutationSource interface {
	UpdateItemFieldValue(context.Context, github.ItemFieldValueUpdate) error
	ClearItemFieldValue(context.Context, github.ItemFieldValueClear) error
	UpdateItemPosition(context.Context, github.ItemPositionUpdate) error
}

type IssueActionSource interface {
	IssueComment(context.Context, string, string) error
	SetIssueClosed(context.Context, string, bool) error
}

type Selection struct {
	OwnerLogin    string
	ProjectNumber int
	ViewNumber    int
}

// boardReadScope binds asynchronous board reads to the complete selection.
// The generation rejects superseded work; the remaining fields make the
// identity check explicit if a selection is replaced while a request races
// cancellation.
type boardReadScope struct {
	host          string
	owner         github.Owner
	projectNumber int
	projectID     string
	viewNumber    int
	generation    uint64
}

func (m Model) currentBoardReadScope() boardReadScope {
	scope := boardReadScope{host: m.host, generation: m.generation}
	if m.selectedOwner != nil {
		scope.owner = *m.selectedOwner
	}
	if m.selectedProject != nil {
		scope.projectNumber = m.selectedProject.Number
	}
	if m.view != nil {
		scope.projectID = m.view.ProjectID
		scope.viewNumber = m.view.Number
	}
	return scope
}

func (scope boardReadScope) matches(m Model) bool {
	return scope.generation == m.generation && scope.host == m.host &&
		m.screen == screenBoard && m.selectedOwner != nil && m.selectedProject != nil && m.view != nil &&
		scope.owner.Login == m.selectedOwner.Login && scope.owner.Kind == m.selectedOwner.Kind &&
		scope.projectNumber == m.selectedProject.Number && scope.projectID == m.view.ProjectID &&
		scope.viewNumber == m.view.Number
}

// pickerReadScope prevents a result from being installed under another project.
type pickerReadScope struct {
	host          string
	owner         github.Owner
	projectNumber int
}

func (m Model) currentPickerReadScope() pickerReadScope {
	scope := pickerReadScope{host: m.host}
	if m.selectedOwner != nil {
		scope.owner = *m.selectedOwner
	}
	if m.selectedProject != nil {
		scope.projectNumber = m.selectedProject.Number
	}
	return scope
}
func (scope pickerReadScope) matches(m Model) bool {
	return m.screen == screenViewPicker && scope == m.currentPickerReadScope()
}

// abandonReads cancels navigation reads, never submitted writes.
func (m *Model) abandonReads() {
	m.cancelDetailRead()
	m.viewFilter = nil
	if m.itemsReader != nil {
		m.itemsReader.Close()
		m.itemsReader = nil
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.generation++
	m.loadingDetail, m.loadingViews, m.projectsLoading = false, false, false
	m.itemsLoading = false
	m.pendingMutationReload = nil
	m.showingSnapshot, m.snapshotLiveStarted, m.snapshotLiveItems, m.snapshotPath = false, false, nil, ""
	m.mutationRefreshScope, m.mutationRefreshFlight = nil, 0
	m.pendingIssueReload = nil
	m.refreshFocusID = ""
	m.tableSubIssues = nil
	m.clearOptimisticChildren()
	m.projectionRevision++
	m.tableEditor = nil
	m.clearIssueMetadataEditor()
}

type screen int

const (
	screenLoading screen = iota
	screenOwnerPicker
	screenProjectPicker
	screenViewPicker
	screenBoard
)

// Model drives the picker and board. Unsupported mutation paths remain
// read-only until their reconciliation and safety rules are implemented.
type Model struct {
	viewFilter *viewFilterState
	source     DiscoverySource
	ctx        context.Context
	cancel     context.CancelFunc
	generation uint64
	selection  Selection
	loading    bool
	discovery  github.Discovery
	view       *github.View
	err        error

	host            string
	debug           bool
	roadmapMappings roadmapMappings
	timelineMonth   string

	screen               screen
	cursor               int
	filter               string
	filtering            bool
	showHelp             bool
	helpOffset           int
	showAPI              bool
	selectedOwner        *github.Owner
	selectedProject      *github.Project
	projectsLoading      bool
	projectsErr          error
	views                []github.ViewSummary
	viewsErr             error
	loadingViews         bool
	viewsCache           map[string]viewsCacheEntry
	boardViewReasons     map[int]string
	pendingRejectedBoard *github.View
	viewPickerNotice     string
	loadingDetail        bool
	status               string // Errors, warnings, and action-required prompts; not routine activity.
	projectItemsState
	boardSnapshots        bool
	showingSnapshot       bool
	snapshotLiveStarted   bool
	snapshotPath          string
	snapshotLiveItems     []github.Item
	itemsLoading          bool
	itemsHasNext          bool
	itemsCursor           string
	projectionCache       *viewProjectionCache
	projectionRevision    uint64
	itemsReader           github.BoardItemsReader
	itemsErr              error
	itemsLoadFrame        int
	itemsTiming           itemsLoadTiming
	pendingMutationReload *boardReadScope
	mutationRefreshID     uint64
	mutationRefreshScope  *boardReadScope
	mutationRefreshFlight uint64
	pendingIssueReload    *boardReadScope
	refreshFocusID        string
	boardViewportState
	tableViewportState
	detailViewportState
	tableAction           *tableActionState
	tableMove             *tableMoveState
	tableEditor           *tableFieldEditor
	nextFieldRequest      uint64
	width                 int
	height                int
	detailVisible         bool
	detailLoading         bool
	detailItemID          string
	detailReadContext     context.Context
	detailReadCancel      context.CancelFunc
	detailCommentCursors  map[string]bool
	detailRequestID       uint64
	detail                *github.ItemDetail
	detailCache           map[string]github.ItemDetail
	detailRenderCache     *detailLineCache
	detailErr             error
	commentEditing        bool
	commentDraft          string
	issueActionConfirm    bool
	issueActionClosing    bool
	issueActionTarget     *issueActionState
	issueActionRefreshing bool
	issueActionPending    *issueActionState
	commentSave           *pendingCommentSave
	nextCommentSave       uint64
	issueMetadataEditor   *issueMetadataEditor
	customActions         []config.Action
	repoPaths             map[string]string
	repoSearchRoots       []string
	actionRunning         bool
	actionPreparing       bool
	actionPrepareID       uint64
	actionCancel          context.CancelFunc
	nextIssueAction       uint64
	nextMetadataEditor    uint64
	quitAfterSaves        bool
	mutationLoading       bool
	mutationSession       *boardMutationSession
	nextMutationSession   uint64
	pendingFilteredMove   *filteredMoveFocus
	openBrowser           func(string) error

	commentMention         *commentMention
	commentMentionRevision uint64
	commentMentionCancel   context.CancelFunc
}

func NewModel(source DiscoverySource) Model {
	return NewModelWithSelection(source, Selection{})
}

func NewModelWithSelection(source DiscoverySource, selection Selection) Model {
	ctx, cancel := context.WithCancel(context.Background())
	return Model{
		source:            source,
		ctx:               ctx,
		cancel:            cancel,
		selection:         selection,
		loading:           true,
		screen:            screenLoading,
		host:              config.DefaultHost(),
		detailCache:       make(map[string]github.ItemDetail),
		detailRenderCache: &detailLineCache{},
		projectionCache:   &viewProjectionCache{},
		openBrowser:       openURLInBrowser,
	}
}

// NewModelWithHost supplies the host displayed in the TUI header.
func NewModelWithHost(source DiscoverySource, selection Selection, host string) Model {
	m := NewModelWithSelection(source, selection)
	if host != "" {
		m.host = host
	}
	return m
}

// SetDebug enables API telemetry in the header and the A inspector overlay.
// It is off by default; enable it with --debug or GH_PROJECTS_TUI_DEBUG=1.
func (m *Model) SetDebug(debug bool) {
	m.debug = debug
}

func (m Model) Init() tea.Cmd {
	if m.debug {
		if _, ok := m.source.(interface{ APIStatus() github.APIStatus }); ok {
			var load tea.Cmd
			if m.selection.OwnerLogin != "" {
				load = resolveSelection(m.source, m.ctx, m.selection, m.generation)
			} else {
				load = discover(m.source, m.ctx, m.generation)
			}
			return tea.Batch(load, apiStatusTick())
		}
	}
	if m.selection.OwnerLogin != "" {
		return resolveSelection(m.source, m.ctx, m.selection, m.generation)
	}
	return discover(m.source, m.ctx, m.generation)
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.quitAfterSaves {
		switch msg := msg.(type) {
		case tea.KeyPressMsg:
			if msg.String() == "ctrl+c" {
				m.quitAfterSaves = false
				return m, m.quit()
			}
			return m, nil
		case tea.PasteMsg:
			return m, nil
		}
	}
	updated, cmd := m.update(msg)
	next := updated.(Model)
	if next.quitAfterSaves {
		switch {
		case next.saveNeedsAttention():
			next.quitAfterSaves = false
			if next.status == "" {
				next.status = "A save needs attention. Press r to reconcile or ctrl+c to force quit."
			}
		case !next.hasPendingSave():
			next.quitAfterSaves = false
			return next, next.quit()
		}
	}
	key, keypress := msg.(tea.KeyPressMsg)
	if !keypress || (key.String() != "ctrl+c" && key.String() != "q") {
		if refresh := next.dispatchMutationViewRefresh(); refresh != nil {
			cmd = tea.Batch(cmd, refresh)
		}
	}
	return next, cmd
}

func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case apiStatusTickMsg:
		if !m.debug {
			return m, nil
		}
		return m, apiStatusTick()
	case commentMentionDebounceMsg:
		return m, m.startCommentMentionSearch(uint64(msg))
	case commentMentionResultsMsg:
		m.applyCommentMentionResults(msg)
		return m, nil
	case tea.PasteMsg:
		m.appendInputText(msg.Content)
		switch m.activeEditor() {
		case commentInput:
			return m, m.scheduleCommentMention()
		case issueMetadataInput:
			if m.issueMetadataEditor.searching && m.issueMetadataEditor.kind == github.IssueAssignees {
				return m, m.scheduleAssigneeSearch()
			}
		}
		return m, nil
	case tea.KeyPressMsg:
		return m.updateKey(msg)
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil
	case itemsLoadingTickMsg:
		if msg.generation != m.generation || !m.itemsLoading || m.screen != screenBoard {
			return m, nil
		}
		m.itemsLoadFrame = (m.itemsLoadFrame + 1) % len(itemsLoadingFrames)
		return m, itemsLoadingTick(m.generation)
	case discoveryMsg:
		return m.updateDiscovery(msg)
	case ownerProjectsMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		if m.screen != screenProjectPicker || m.selectedOwner == nil || *m.selectedOwner != msg.owner {
			return m, nil
		}
		m.projectsLoading = false
		m.projectsErr = msg.err
		if msg.err == nil {
			if m.discovery.Projects == nil {
				m.discovery.Projects = map[string][]github.Project{}
			}
			m.discovery.Projects[msg.owner.Login] = msg.projects
			m.cursor = 0
		}
		return m, nil
	case viewsMsg:
		if msg.generation != m.generation || !msg.scope.matches(m) {
			return m, nil
		}
		m.loadingViews = false
		m.views = msg.views
		m.viewsErr = msg.err
		if msg.err != nil {
			m.err = msg.err
			m.status = fmt.Sprintf("View list failed: %v", msg.err)
			return m, nil
		}
		if m.selectedOwner != nil && m.selectedProject != nil {
			m.storeViews(*m.selectedOwner, m.selectedProject.Number, msg.views)
		}
		m.err = nil
		m.status = ""
		m.screen = screenViewPicker
		m.cursor = 0
		m.filter = ""
		m.filtering = false
		m.boardViewReasons = make(map[int]string)
		if m.pendingRejectedBoard != nil {
			if m.pendingRejectedBoard.Layout == github.BoardLayout {
				if compatibility := evaluateViewCompatibility(*m.pendingRejectedBoard); !compatibility.supported() {
					m.boardViewReasons[m.pendingRejectedBoard.Number] = compatibility.summary()
				}
			}
			m.pendingRejectedBoard = nil
		}
		return m, nil
	case viewDetailMsg:
		if msg.generation != m.generation || !msg.scope.matches(m) {
			return m, nil
		}
		m.loadingDetail = false
		m.loading = false
		if msg.err != nil {
			m.err = msg.err
			m.status = fmt.Sprintf("View load failed: %v", msg.err)
			return m, nil
		}
		if msg.view == nil {
			m.status = "View load returned no view"
			return m, nil
		}
		if compatibility := m.viewCompatibility(*msg.view); !compatibility.supported() {
			if msg.view.Layout == github.BoardLayout {
				if m.boardViewReasons == nil {
					m.boardViewReasons = make(map[int]string)
				}
				m.boardViewReasons[msg.view.Number] = compatibility.summary()
			}
			m.rejectView(*msg.view, compatibility)
			return m, nil
		}
		m.view = msg.view
		m.timelineMonth = time.Now().Format("2006-01")
		m.tableRow = 0
		m.tableFocusID = ""
		m.tableMove = nil
		m.tableEditor = nil
		m.err = nil
		m.status = ""
		m.screen = screenBoard
		m.cursor = 0
		return m, m.startItemsLoadWithSpinner()
	case boardSnapshotMsg:
		return m.applyBoardSnapshot(msg)
	case itemsPageMsg:
		return m.updateItems(msg)
	case viewFilterSavedMsg:
		return m.updateViewFilterSaved(msg)
	case selectedFieldsLoadedMsg:
		return m.updateSelectedFieldsLoaded(msg)
	case mutationViewRefreshMsg:
		return m.updateMutationViewRefresh(msg)
	case subIssuesMsg:
		return m.updateSubIssues(msg)
	case viewRefreshMsg:
		return m.updateViewRefresh(msg)
	case issueCommentsMsg:
		return m.updateIssueComments(msg)
	case itemDetailMsg:
		if msg.generation != m.generation || !msg.scope.matches(m) || !m.detailVisible || msg.itemID != m.detailItemID || msg.requestID != m.detailRequestID {
			return m, nil
		}
		m.detailLoading = false
		m.detailErr = msg.err
		if msg.err == nil && msg.detail != nil {
			m.detail = msg.detail
			if msg.streamComments && msg.detail.Content != nil && msg.detail.Content.Kind == "Issue" && msg.detail.Content.ID != "" {
				return m, m.beginIssueComments()
			}
			m.cacheItemDetail(*msg.detail)
			m.cancelDetailRead()
		}
		return m, nil
	case itemDetailDebounceMsg:
		if msg.generation != m.generation || !msg.scope.matches(m) || !m.detailVisible || msg.itemID != m.detailItemID || msg.requestID != m.detailRequestID {
			return m, nil
		}
		return m, m.loadItemDetailCmd(msg.itemID, msg.requestID, msg.scope)
	case boardMutationMsg:
		return m.updateBoardMutation(msg)
	case mutationReadbackMsg:
		return m.updateMutationReadback(msg)
	case mutationSettleMsg:
		return m.updateMutationSettle(msg)
	case browserOpenMsg:
		if msg.generation != m.generation {
			return m, nil
		}
		if msg.err != nil {
			m.status = fmt.Sprintf("Could not open browser (%v). Copy this URL to open it manually: %s", msg.err, msg.url)
		} else if msg.fallback {
			m.status = "This item has no browser URL; opened the project instead."
		} else {
			m.status = ""
		}
		return m, nil
	case issueActionMsg:
		return m.updateIssueAction(msg)
	case commentSavedMsg:
		return m.updateCommentSaved(msg)
	case issueReadbackMsg:
		return m.updateIssueReadback(msg)
	case metadataLoadedMsg:
		return m.updateMetadataLoaded(msg)
	case assigneeSearchDebounceMsg:
		if editor := m.issueMetadataEditor; editor != nil && editor.id == msg.editorID && editor.searchRevision == msg.revision && editor.scope.matches(m) {
			return m, m.startAssigneeSearch("")
		}
		return m, nil
	case assigneeSearchMsg:
		return m.updateAssigneeSearch(msg)
	case metadataWriteMsg:
		return m.updateMetadataWrite(msg)
	case metadataReadbackMsg:
		return m.updateMetadataReadback(msg)
	case customActionDoneMsg:
		return m.updateCustomActionDone(msg)
	case customActionPreparedMsg:
		return m.updateCustomActionPrepared(msg)
	case tableActionMsg:
		return m.updateTableAction(msg)
	case tableActionReadbackMsg:
		return m.updateTableActionReadback(msg)
	}
	return m, nil
}

type apiStatusTickMsg struct{}

func apiStatusTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return apiStatusTickMsg{} })
}

func (m Model) updateDiscovery(msg discoveryMsg) (tea.Model, tea.Cmd) {
	if msg.generation != m.generation {
		return m, nil
	}
	m.loading = false
	m.discovery = msg.discovery
	m.view = msg.view
	m.err = msg.err
	if msg.err != nil && len(msg.discovery.Owners) == 0 {
		m.screen = screenOwnerPicker
		m.cursor = 0
		return m, nil
	}
	// Direct-selection path (explicit --owner/--project/--view).
	if m.selection.OwnerLogin != "" {
		if m.view != nil {
			if compatibility := m.viewCompatibility(*m.view); !compatibility.supported() {
				m.setDiscoverySelection()
				rejected := *m.view
				m.rejectView(rejected, compatibility)
				notice := m.status
				m.views = nil
				cmd := m.startViewsLoad()
				m.viewPickerNotice = notice
				m.pendingRejectedBoard = &rejected
				return m, cmd
			}
			m.enterBoardFromDiscovery()
			return m, m.startItemsLoadWithSpinner()
		}
		if m.err != nil {
			m.screen = screenOwnerPicker
			return m, nil
		}
		owner := findOwner(m.discovery, m.selection.OwnerLogin)
		if owner == nil {
			m.screen = screenOwnerPicker
			return m, nil
		}
		m.selectedOwner = owner
		if m.selection.ProjectNumber == 0 {
			m.screen = screenProjectPicker
			m.cursor = 0
			m.projectsErr = nil
			if m.ownerProjectsLoaded(*owner) {
				return m, nil
			}
			return m, m.startOwnerProjectsLoad()
		}
		if project := findProject(m.discovery, owner.Login, m.selection.ProjectNumber); project != nil {
			m.selectedProject = project
			cmd := (&m).startViewsLoad()
			return m, cmd
		}
		m.screen = screenProjectPicker
		m.cursor = 0
		m.projectsErr = nil
		if m.ownerProjectsLoaded(*owner) {
			return m, nil
		}
		return m, m.startOwnerProjectsLoad()
	}
	m.screen = screenOwnerPicker
	m.cursor = 0
	return m, nil
}

func (m *Model) enterBoardFromDiscovery() {
	m.screen = screenBoard
	m.timelineMonth = time.Now().Format("2006-01")
	m.cursor = 0
	m.tableRow = 0
	m.tableFocusID = ""
	m.tableAction = nil
	m.tableMove = nil
	m.tableEditor = nil
	m.setDiscoverySelection()
}

func (m *Model) setDiscoverySelection() {
	for _, owner := range m.discovery.Owners {
		if strings.EqualFold(owner.Login, m.selection.OwnerLogin) {
			ownerCopy := owner
			m.selectedOwner = &ownerCopy
			for _, project := range m.discovery.Projects[owner.Login] {
				if project.Number == m.selection.ProjectNumber {
					projectCopy := project
					m.selectedProject = &projectCopy
					break
				}
			}
			break
		}
	}
}

func (m *Model) rejectView(view github.View, compatibility viewCompatibility) {
	m.view = nil
	m.loading = false
	m.loadingDetail = false
	m.replaceProjectItems(nil)
	m.itemsLoading = false
	m.itemsHasNext = false
	m.itemsCursor = ""
	m.itemsErr = nil
	m.clearDetail()
	m.detailCache = nil
	m.screen = screenViewPicker
	m.cursor = 0
	m.viewsErr = nil
	m.loadingViews = false
	m.status = unsupportedViewStatus(view, compatibility)
	m.viewPickerNotice = m.status

	for _, summary := range m.views {
		if summary.Number == view.Number {
			return
		}
	}
	m.views = []github.ViewSummary{{ID: view.ID, Number: view.Number, Name: view.Name, Layout: view.Layout}}
}

func (m *Model) ownerProjectsLoaded(owner github.Owner) bool {
	if _, ok := m.source.(OwnerProjectsSource); !ok {
		return true
	}
	projects, ok := m.discovery.Projects[owner.Login]
	return ok && projects != nil
}

func (m *Model) startOwnerProjectsLoad() tea.Cmd {
	if m.selectedOwner == nil {
		return nil
	}
	owner := *m.selectedOwner
	generation := m.generation
	ctx := m.ctx
	source := m.source
	m.projectsLoading = true
	m.projectsErr = nil
	return func() tea.Msg {
		loader, ok := source.(OwnerProjectsSource)
		if !ok {
			return ownerProjectsMsg{owner: owner, generation: generation}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		projects, err := loader.OwnerProjects(ctx, owner)
		return ownerProjectsMsg{owner: owner, projects: projects, err: err, generation: generation}
	}
}

func (m *Model) startViewsLoad() tea.Cmd {
	m.abandonReads()
	m.screen = screenViewPicker
	m.view = nil
	m.clearDetail()
	m.detailCache = nil
	m.replaceProjectItems(nil)
	m.itemsLoading = false
	m.itemsHasNext = false
	m.itemsCursor = ""
	m.itemsErr = nil
	m.loadingViews = true
	m.views = nil
	m.viewsErr = nil
	m.boardViewReasons = nil
	m.pendingRejectedBoard = nil
	m.viewPickerNotice = ""
	m.cursor = 0
	m.filter = ""
	m.filtering = false
	owner := *m.selectedOwner
	project := m.selectedProject.Number
	generation := m.generation
	scope := m.currentPickerReadScope()
	ctx := m.ctx
	source := m.source
	return func() tea.Msg {
		lister, ok := source.(ViewsSource)
		if !ok {
			return viewsMsg{scope: scope, err: fmt.Errorf("view listing is not supported by this client"), generation: generation}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		views, err := lister.ListViews(ctx, owner, project)
		return viewsMsg{scope: scope, views: views, err: err, generation: generation}
	}
}

func (m *Model) loadViewsCmd() (tea.Model, tea.Cmd) {
	cmd := m.startViewsLoad()
	return *m, cmd
}

func (m *Model) openViewCmd(owner github.Owner, projectNumber, viewNumber int) tea.Cmd {
	m.abandonReads()
	m.loadingDetail = true
	generation := m.generation
	scope := m.currentPickerReadScope()
	ctx := m.ctx
	source := m.source
	return func() tea.Msg {
		loader, ok := source.(ViewSource)
		if !ok {
			return viewDetailMsg{scope: scope, err: fmt.Errorf("view selection is not supported by this client"), generation: generation}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		view, err := loader.OpenView(ctx, owner, projectNumber, viewNumber)
		if err != nil {
			return viewDetailMsg{scope: scope, err: err, generation: generation}
		}
		return viewDetailMsg{scope: scope, view: &view, generation: generation}
	}
}

func (m *Model) startItemsLoad() tea.Cmd {
	m.cancelDetailRead()
	if m.selectedOwner == nil || m.selectedProject == nil || m.view == nil {
		return nil
	}
	if m.itemsReader != nil {
		m.itemsReader.Close()
		m.itemsReader = nil
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.generation++
	m.pendingMutationReload = nil
	m.showingSnapshot, m.snapshotLiveStarted, m.snapshotLiveItems, m.snapshotPath = false, false, nil, ""
	m.mutationRefreshScope, m.mutationRefreshFlight = nil, 0
	m.resetSubIssueReads()
	m.clearOptimisticChildren()
	m.pendingIssueReload = nil
	m.refreshFocusID = ""
	m.replaceProjectItems(nil)
	m.itemsLoading = true
	m.itemsHasNext = false
	m.itemsCursor = ""
	m.itemsErr = nil
	m.itemsLoadFrame = 0
	m.itemsTiming = itemsLoadTiming{}
	if m.debug {
		m.itemsTiming.started = time.Now()
	}
	m.boardLane = 0
	m.boardCard = 0
	m.boardFocusID = ""
	if !m.isRowLayout() {
		m.tableRow = 0
		m.tableFocusID = ""
	}
	m.detailVisible = false
	m.detailLoading = false
	m.clearIssueMetadataEditor()
	m.detailItemID = ""
	m.detail = nil
	m.detailCache = nil
	m.detailErr = nil
	if source, ok := m.source.(BoardItemsReadSource); ok && !m.isTimeline() {
		ctx := m.ctx
		if m.debug {
			ctx, m.itemsTiming.telemetry = github.WithBoardReadTelemetry(ctx)
		}
		m.itemsReader = source.OpenBoardItems(ctx, *m.selectedOwner, m.selectedProject.Number, m.view.Filter, boardReadFields(*m.view))
	}
	return tea.Batch(m.itemsPageCmd("", true), m.snapshotCommand(false))
}

func (m *Model) startItemsLoadWithSpinner() tea.Cmd {
	load := m.startItemsLoad()
	if load == nil {
		return nil
	}
	return tea.Batch(itemsLoadingTick(m.generation), load)
}

func (m *Model) startItemsLoadPreservingFocus() tea.Cmd {
	focusID := ""
	if item, ok := m.selectedItem(); ok {
		focusID = item.ID
	}
	load := m.startItemsLoadWithSpinner()
	if load != nil {
		m.refreshFocusID = focusID
	}
	return load
}

func (m *Model) itemsPageCmd(after string, reset bool) tea.Cmd {
	if m.selectedOwner == nil || m.selectedProject == nil || m.view == nil {
		return nil
	}
	owner := *m.selectedOwner
	project := m.selectedProject.Number
	filter := m.view.Filter
	fields := boardReadFields(*m.view)
	generation := m.generation
	scope := m.currentBoardReadScope()
	ctx := m.ctx
	source := m.source
	reader := m.itemsReader
	timeline := m.isTimeline()
	return func() tea.Msg {
		if reader != nil {
			started := time.Now()
			batch, err := reader.Next()
			if err != nil || !batch.HasNext {
				reader.Close()
			}
			return itemsPageMsg{
				page:  github.ItemsPage{Items: batch.Items, HasNext: batch.HasNext},
				after: after, reset: reset || batch.Reset, reader: reader, err: err,
				generation: generation, scope: scope, duration: time.Since(started),
			}
		}
		loader, ok := source.(ItemsSource)
		if !ok {
			return itemsPageMsg{after: after, reset: reset, err: fmt.Errorf("item loading is not supported by this client"), generation: generation, scope: scope}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		started := time.Now()
		var page github.ItemsPage
		var err error
		if selective, ok := source.(BoardItemsSource); ok && !timeline {
			page, err = selective.PageBoardItems(ctx, owner, project, filter, after, fields)
		} else {
			page, err = loader.PageItems(ctx, owner, project, filter, after)
		}
		return itemsPageMsg{page: page, after: after, reset: reset, err: err, generation: generation, scope: scope, duration: time.Since(started)}
	}
}

func boardReadFields(view github.View) []github.Field {
	fields := append([]github.Field(nil), view.Fields...)
	fields = append(fields, view.GroupByFields...)
	fields = append(fields, view.VerticalGroupBy...)
	for _, sort := range view.SortByFields {
		fields = append(fields, sort.Field)
	}
	return fields
}

func (m Model) updateItems(msg itemsPageMsg) (tea.Model, tea.Cmd) {
	if msg.generation != m.generation || !msg.scope.matches(m) || m.loadingDetail {
		if msg.reader != nil {
			msg.reader.Close()
			if msg.generation == m.generation {
				m.itemsReader = nil
			}
		}
		return m, nil
	}
	if !m.itemsTiming.started.IsZero() {
		m.itemsTiming.pages++
		m.itemsTiming.fetch += msg.duration
		m.itemsTiming.slowest = max(m.itemsTiming.slowest, msg.duration)
		if m.itemsTiming.pages == 1 {
			m.itemsTiming.first = time.Since(m.itemsTiming.started)
		}
		if msg.err != nil || !msg.page.HasNext {
			m.itemsTiming.total = time.Since(m.itemsTiming.started)
		}
	}
	m.snapshotLiveStarted = true
	var discardSnapshot tea.Cmd
	if m.showingSnapshot {
		if msg.reset {
			m.snapshotLiveItems = nil
		}
		m.snapshotLiveItems = append(m.snapshotLiveItems, msg.page.Items...)
		if msg.err == nil && msg.page.HasNext {
			return m, m.itemsPageCmd(msg.page.EndCursor, false)
		}
		if item, ok := m.selectedItem(); ok {
			m.refreshFocusID = item.ID
		}
		m.replaceProjectItems(nil)
		if msg.err == nil {
			msg.page.Items = m.snapshotLiveItems
		} else if m.snapshotPath != "" {
			discardSnapshot = removeBoardSnapshot(m.snapshotPath)
		}
		m.showingSnapshot, m.snapshotLiveItems, m.snapshotPath = false, nil, ""
	}
	if msg.reset {
		if len(m.items) > 0 && m.refreshFocusID == "" {
			if item, ok := m.selectedItem(); ok {
				m.refreshFocusID = item.ID
			}
		}
		m.replaceProjectItems(nil)
		m.boardLane = 0
		m.boardCard = 0
		m.boardFocusID = ""
	}
	if msg.err != nil {
		m.refreshFocusID = ""
		m.itemsLoading = false
		m.itemsErr = msg.err
		m.itemsHasNext = false
		m.itemsReader = nil
		if m.isRowLayout() {
			m.clampTableRow(true)
		}
		return m, tea.Batch(discardSnapshot, m.finishMutationReload())
	}
	m.appendProjectItems(msg.page.Items)
	m.itemsHasNext = msg.page.HasNext
	m.itemsCursor = msg.page.EndCursor
	m.itemsErr = nil
	if m.refreshFocusID != "" {
		if m.isRowLayout() {
			m.tableFocusID = m.refreshFocusID
		} else {
			m.boardFocusID = m.refreshFocusID
		}
	}
	if msg.page.HasNext {
		m.itemsLoading = true
		if m.isRowLayout() {
			m.clampTableRow(false)
		} else {
			m.clampBoardCursor()
		}
		return m, m.itemsPageCmd(msg.page.EndCursor, false)
	}
	m.itemsLoading = false
	m.itemsReader = nil
	if m.isRowLayout() {
		m.clampTableRow(!m.subIssuesPending())
	} else {
		m.clampBoardCursor()
	}
	m.reconcileFilteredMoveFocus()
	m.refreshFocusID = ""
	return m, tea.Batch(m.snapshotCommand(true), m.finishMutationReload(), m.loadExpandedSubIssues())
}

func (m *Model) finishMutationReload() tea.Cmd {
	scope := m.pendingMutationReload
	m.pendingMutationReload = nil
	if scope != nil && scope.matches(*m) {
		if m.detailVisible {
			m.pendingIssueReload = scope
			return nil
		}
		return m.startItemsLoadPreservingFocus()
	}
	return nil
}

func (m *Model) reconcileFilteredMoveFocus() {
	pending := m.pendingFilteredMove
	if pending == nil {
		return
	}
	m.pendingFilteredMove = nil
	for _, item := range m.items {
		if item.ID == pending.itemID {
			return
		}
	}
	for index, candidate := range []string{pending.nextID, pending.previousID} {
		if candidate == "" {
			continue
		}
		m.boardFocusID = candidate
		m.clampBoardCursor()
		if m.boardFocusID == candidate {
			which := "next"
			if index == 1 {
				which = "previous"
			}
			m.status = "Move saved; card no longer matches this saved filter. Focus moved to the " + which + " remaining card."
			return
		}
	}
	m.boardFocusID = ""
	lanes := m.boardLanes()
	if len(lanes) > 0 {
		m.boardLane = pending.laneIndex
		if m.boardLane < 0 {
			m.boardLane = 0
		}
		if m.boardLane >= len(lanes) {
			m.boardLane = len(lanes) - 1
		}
	}
	m.boardCard = 0
	m.status = "Move saved; card no longer matches this saved filter. The lane is empty."
}

func (m *Model) cancelItemsLoad() {
	if !m.itemsLoading {
		return
	}
	if m.cancel != nil {
		m.cancel()
	}
	if m.itemsReader != nil {
		m.itemsReader.Close()
		m.itemsReader = nil
	}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.generation++
	m.itemsLoading = false
}

func (m *Model) openItemDetailCmd() tea.Cmd {
	if m.detailLoading || m.loadingDetail {
		return nil
	}
	item, ok := m.selectedItem()
	if !ok || m.selectedOwner == nil || m.selectedProject == nil {
		return nil
	}
	m.detailVisible = true
	m.detailItemID = item.ID
	m.detailRequestID++
	if m.isRowLayout() {
		m.tableFocusID = item.ID
	} else {
		m.boardFocusID = item.ID
	}
	m.detail = nil
	m.detailErr = nil
	m.detailOffset = 0
	m.detailShowAll = false
	if cached, ok := m.detailCache[item.ID]; ok {
		m.detail = &cached
		m.detailLoading = false
		return nil
	}
	m.detailLoading = true
	requestID := m.detailRequestID
	generation := m.generation
	scope := m.currentBoardReadScope()
	return tea.Tick(150*time.Millisecond, func(time.Time) tea.Msg {
		return itemDetailDebounceMsg{itemID: item.ID, requestID: requestID, generation: generation, scope: scope}
	})
}

func (m *Model) loadItemDetailCmd(itemID string, requestID uint64, scope boardReadScope) tea.Cmd {
	owner := *m.selectedOwner
	project := m.selectedProject.Number
	generation := m.generation
	m.resetDetailReadContext()
	ctx := m.detailReadContext
	source := m.source
	outsideProject := false
	if m.isTable() {
		rows := m.viewProjection()
		if index, ok := rows.tableRowsByID[itemID]; ok {
			outsideProject = rows.items[index].OutsideProject
		}
	}
	return func() tea.Msg {
		if loader, ok := source.(streamedIssueDetailSource); ok {
			var detail github.ItemDetail
			var err error
			if outsideProject {
				detail, err = loader.LoadIssueBody(ctx, itemID)
			} else {
				detail, err = loader.LoadItemFields(ctx, owner, project, itemID)
			}
			return itemDetailMsg{itemID: itemID, requestID: requestID, detail: &detail, err: err, generation: generation, scope: scope, streamComments: true}
		}
		if outsideProject {
			loader, ok := source.(interface {
				LoadIssueDetail(context.Context, string) (github.ItemDetail, error)
			})
			if !ok {
				return itemDetailMsg{itemID: itemID, requestID: requestID, err: fmt.Errorf("nested issue detail is unavailable"), generation: generation, scope: scope}
			}
			detail, err := loader.LoadIssueDetail(ctx, itemID)
			return itemDetailMsg{itemID: itemID, requestID: requestID, detail: &detail, err: err, generation: generation, scope: scope}
		}
		loader, ok := source.(ItemDetailSource)
		if !ok {
			return itemDetailMsg{itemID: itemID, requestID: requestID, err: fmt.Errorf("item detail is not supported by this client"), generation: generation, scope: scope}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		detail, err := loader.LoadItemDetail(ctx, owner, project, itemID)
		return itemDetailMsg{itemID: itemID, requestID: requestID, detail: &detail, err: err, generation: generation, scope: scope}
	}
}

func (m *Model) moveCursor(delta int) {
	n := m.currentListLen()
	if n == 0 {
		m.cursor = 0
		return
	}
	m.cursor += delta
	if m.cursor < 0 {
		m.cursor = 0
	}
	if m.cursor >= n {
		m.cursor = n - 1
	}
}

func (m *Model) goBack() tea.Cmd {
	if m.screen == screenBoard || m.screen == screenViewPicker || m.screen == screenProjectPicker {
		m.abandonReads()
	}
	m.filter = ""
	m.filtering = false
	m.cursor = 0
	m.status = ""
	switch m.screen {
	case screenViewPicker:
		m.screen = screenProjectPicker
		m.views = nil
	case screenProjectPicker:
		m.screen = screenOwnerPicker
		m.selectedOwner = nil
		m.selectedProject = nil
	case screenBoard:
		m.cancelItemsLoad()
		if m.selectedProject != nil {
			m.screen = screenViewPicker
			m.view = nil
			m.clearDetail()
			if len(m.views) == 0 {
				return m.loadViewsCmdFunc()
			}
		}
	}
	return nil
}

func (m *Model) loadViewsCmdFunc() tea.Cmd {
	return m.startViewsLoad()
}

func (m *Model) selectCurrent() tea.Cmd {
	m.status = ""
	switch m.screen {
	case screenOwnerPicker:
		owners := m.filteredOwners()
		if len(owners) == 0 {
			return nil
		}
		selected := owners[m.cursor]
		m.abandonReads()
		m.selectedOwner = &selected
		m.selectedProject = nil
		m.screen = screenProjectPicker
		m.cursor = 0
		m.filter = ""
		m.projectsErr = nil
		if m.ownerProjectsLoaded(selected) {
			return nil
		}
		return m.startOwnerProjectsLoad()
	case screenProjectPicker:
		if m.projectsLoading || m.selectedOwner == nil {
			return nil
		}
		if m.projectsErr != nil {
			return nil
		}
		projects := m.filteredProjects()
		if len(projects) == 0 {
			return nil
		}
		selected := projects[m.cursor]
		m.abandonReads()
		m.selectedProject = &selected
		if cached, ok := m.cachedViews(*m.selectedOwner, selected.Number); ok {
			m.views = cached
			m.viewsErr = nil
			m.loadingViews = false
			m.err = nil
			m.status = ""
			m.screen = screenViewPicker
			m.cursor = 0
			m.filter = ""
			m.filtering = false
			m.boardViewReasons = make(map[int]string)
			return nil
		}
		return m.loadViewsCmdFunc()
	case screenViewPicker:
		views := m.filteredViews()
		if len(views) == 0 || m.selectedOwner == nil || m.selectedProject == nil {
			return nil
		}
		selected := views[m.cursor]
		summaryView := github.View{ProjectID: m.selectedProject.ID, ID: selected.ID, Number: selected.Number, Name: selected.Name, Layout: selected.Layout}
		_, mapped := m.roadmapMappings.Find(m.host, summaryView.ProjectID, summaryView.ID)
		if summaryView.Layout != github.RoadmapLayout || !mapped {
			if compatibility := evaluateViewCompatibility(summaryView); !compatibility.supported() {
				m.status = unsupportedViewStatus(summaryView, compatibility)
				return nil
			}
		}
		m.loadingDetail = true
		m.loading = false
		m.status = ""
		owner := *m.selectedOwner
		project := m.selectedProject.Number
		return m.openViewCmd(owner, project, selected.Number)
	case screenBoard:
		return nil
	}
	return nil
}

func (m *Model) refresh() tea.Cmd {
	if m.viewFilter != nil {
		m.status = "Discard the filter preview with ctrl+g before refreshing saved settings"
		return nil
	}
	// Repeated refresh keys join the current UI read rather than restarting it.
	if m.itemsLoading || m.loadingDetail || m.loadingViews || m.projectsLoading {
		return nil
	}
	m.viewFilter = nil
	if source, ok := m.source.(interface{ InvalidateReads() }); ok {
		source.InvalidateReads()
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.generation++
	m.itemsLoading = false
	m.loading = m.screen == screenLoading
	m.cancelSubIssueReads()
	m.err = nil
	m.viewsErr = nil
	m.projectsErr = nil
	m.status = ""
	switch m.screen {
	case screenProjectPicker:
		if m.selectedOwner != nil {
			if _, ok := m.source.(OwnerProjectsSource); ok {
				return m.startOwnerProjectsLoad()
			}
		}
		return nil
	case screenViewPicker:
		if m.selectedOwner != nil && m.selectedProject != nil {
			delete(m.viewsCache, viewsCacheKey(*m.selectedOwner, m.selectedProject.Number))
			m.loadingViews = true
			owner := *m.selectedOwner
			project := m.selectedProject.Number
			generation := m.generation
			scope := m.currentPickerReadScope()
			ctx := m.ctx
			source := m.source
			return func() tea.Msg {
				lister, ok := source.(ViewsSource)
				if !ok {
					return viewsMsg{scope: scope, err: fmt.Errorf("view listing is not supported by this client"), generation: generation}
				}
				views, err := lister.ListViews(ctx, owner, project)
				return viewsMsg{scope: scope, views: views, err: err, generation: generation}
			}
		}
		m.loading = true
		m.screen = screenLoading
		if m.selection.OwnerLogin != "" {
			return resolveSelection(m.source, m.ctx, m.selection, m.generation)
		}
		return discover(m.source, m.ctx, m.generation)
	case screenBoard:
		if m.view != nil && m.selectedOwner != nil && m.selectedProject != nil {
			return m.refreshSavedView()
		}
		m.loading = true
		m.screen = screenLoading
		return discover(m.source, m.ctx, m.generation)
	default:
		m.loading = true
		m.screen = screenLoading
		m.view = nil
		if m.selection.OwnerLogin != "" {
			return resolveSelection(m.source, m.ctx, m.selection, m.generation)
		}
		return discover(m.source, m.ctx, m.generation)
	}
}

func (m *Model) openBrowserCmd() tea.Cmd {
	target, fallback, err := m.browserTarget()
	if err != nil {
		m.status = err.Error()
		return nil
	}
	if m.openBrowser == nil {
		m.status = "Browser opening is unavailable. Copy this URL to open it manually: " + target
		return nil
	}
	opener := m.openBrowser
	generation := m.generation
	return func() tea.Msg {
		return browserOpenMsg{generation: generation, url: target, fallback: fallback, err: opener(target)}
	}
}

func (m Model) browserTarget() (string, bool, error) {
	itemURLMissing := false
	if m.screen == screenBoard {
		if m.detailVisible && m.detail != nil && m.detail.Content != nil {
			if target := validBrowserURL(m.detail.Content.URL); target != "" {
				return target, false, nil
			}
		}
		if item, ok := m.selectedItem(); ok {
			if item.Content != nil {
				if target := validBrowserURL(item.Content.URL); target != "" {
					return target, false, nil
				}
			}
			itemURLMissing = true
		}
	}
	if m.selectedProject != nil {
		if target := validBrowserURL(m.selectedProject.URL); target != "" {
			return target, itemURLMissing, nil
		}
		if m.selectedOwner != nil && m.selectedProject.Number > 0 {
			ownerPath := "users"
			if m.selectedOwner.Kind == github.OrganizationOwner {
				ownerPath = "orgs"
			}
			return (&url.URL{Scheme: "https", Host: m.host, Path: fmt.Sprintf("/%s/%s/projects/%d", ownerPath, url.PathEscape(m.selectedOwner.Login), m.selectedProject.Number)}).String(), itemURLMissing, nil
		}
	}
	if m.selectedOwner != nil {
		return (&url.URL{Scheme: "https", Host: m.host, Path: "/" + url.PathEscape(m.selectedOwner.Login)}).String(), itemURLMissing, nil
	}
	return "", false, fmt.Errorf("Select an issue or project before opening the browser.")
}

func validBrowserURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return ""
	}
	return parsed.String()
}

func findOwner(discovery github.Discovery, login string) *github.Owner {
	for _, owner := range discovery.Owners {
		if strings.EqualFold(owner.Login, login) {
			ownerCopy := owner
			return &ownerCopy
		}
	}
	return nil
}

func findProject(discovery github.Discovery, ownerLogin string, number int) *github.Project {
	for _, project := range discovery.Projects[ownerLogin] {
		if project.Number == number {
			projectCopy := project
			return &projectCopy
		}
	}
	return nil
}

func (m Model) currentListLen() int {
	switch m.screen {
	case screenOwnerPicker:
		return len(m.filteredOwners())
	case screenProjectPicker:
		if m.projectsLoading || m.projectsErr != nil {
			return 0
		}
		return len(m.filteredProjects())
	case screenViewPicker:
		return len(m.filteredViews())
	default:
		return 0
	}
}

func matchesFilter(haystack, needle string) bool {
	if needle == "" {
		return true
	}
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

func (m Model) filteredOwners() []github.Owner {
	var out []github.Owner
	for _, owner := range m.discovery.Owners {
		if matchesFilter(owner.Login, m.filter) {
			out = append(out, owner)
		}
	}
	return out
}

func (m Model) filteredProjectsWith(ownerLogin, filter string) []github.Project {
	var out []github.Project
	for _, project := range m.discovery.Projects[ownerLogin] {
		if matchesFilter(project.Title, filter) || matchesFilter(fmt.Sprintf("%d", project.Number), filter) {
			out = append(out, project)
		}
	}
	return out
}

func (m Model) filteredProjects() []github.Project {
	if m.selectedOwner == nil {
		return nil
	}
	return m.filteredProjectsWith(m.selectedOwner.Login, m.filter)
}

func (m Model) filteredViews() []github.ViewSummary {
	var out []github.ViewSummary
	for _, view := range m.views {
		if matchesFilter(view.Name, m.filter) || matchesFilter(fmt.Sprintf("%d", view.Number), m.filter) || matchesFilter(string(view.Layout), m.filter) {
			out = append(out, view)
		}
	}
	return out
}

func (m Model) View() tea.View {
	content := lipgloss.JoinVertical(lipgloss.Left, m.renderHeader(), m.renderScreen(), m.renderFooter())
	view := tea.NewView(content)
	view.AltScreen = true
	return view
}

func (m Model) breadcrumb() string {
	parts := []string{}
	if m.selectedOwner != nil {
		parts = append(parts, m.selectedOwner.Login)
	}
	if m.selectedProject != nil {
		parts = append(parts, fmt.Sprintf("#%d %s", m.selectedProject.Number, m.selectedProject.Title))
	}
	if m.view != nil {
		parts = append(parts, fmt.Sprintf("view #%d %s", m.view.Number, m.view.Name))
	} else if m.screen == screenViewPicker && m.selectedProject != nil {
		parts = append(parts, "views")
	}
	if len(parts) == 0 {
		return "owners"
	}
	return strings.Join(parts, " / ")
}

func (m Model) renderOwnerPicker(b *strings.Builder) {
	if m.err != nil && len(m.discovery.Owners) == 0 {
		b.WriteString(errorStyle.Render("Discovery failed: "+m.err.Error()) + "\n")
		b.WriteString(mutedStyle.Render("Press r to retry, q to quit.") + "\n")
		return
	}
	b.WriteString(m.pickerHeading("Owners", "select an owner"))
	b.WriteString("\n")
	b.WriteString(m.filterLine())
	owners := m.filteredOwners()
	if len(owners) == 0 {
		b.WriteString(mutedStyle.Render("No matching owners.") + "\n")
	} else {
		for i, owner := range owners {
			count, ok := m.discovery.Projects[owner.Login]
			label := fmt.Sprintf("%-24s %d projects", owner.Login, len(count))
			if !ok || count == nil {
				label = fmt.Sprintf("%-24s … projects", owner.Login)
			}
			b.WriteString(m.pickerRow(i == m.cursor, label) + "\n")
		}
	}
	m.renderDiscoveryErrors(b)
}

func (m Model) renderProjectPicker(b *strings.Builder) {
	if m.selectedOwner == nil {
		b.WriteString(mutedStyle.Render("No owner selected. Press esc to go back.") + "\n")
		return
	}
	if m.err != nil {
		b.WriteString(errorStyle.Render("Error: "+m.err.Error()) + "\n")
	}
	b.WriteString(m.pickerHeading("Projects", "for "+m.selectedOwner.Login))
	b.WriteString("\n")
	if m.projectsLoading {
		b.WriteString(sectionStyle.Render(fmt.Sprintf("Loading projects for %s...", m.selectedOwner.Login)) + "\n")
		return
	}
	if m.projectsErr != nil {
		b.WriteString(errorStyle.Render("Project list failed: "+m.projectsErr.Error()) + "\n")
		b.WriteString(mutedStyle.Render("Press r to retry, esc to go back.") + "\n")
		return
	}
	b.WriteString(m.filterLine())
	projects := m.filteredProjects()
	if len(projects) == 0 {
		b.WriteString(mutedStyle.Render("No matching projects.") + "\n")
	} else {
		for i, project := range projects {
			title := project.Title
			if title == "" {
				title = "(untitled)"
			}
			label := fmt.Sprintf("#%-4d %s", project.Number, title)
			b.WriteString(m.pickerRow(i == m.cursor, label) + "\n")
		}
	}
}

func (m Model) renderViewPicker(b *strings.Builder) {
	if m.selectedOwner == nil || m.selectedProject == nil {
		b.WriteString(mutedStyle.Render("No project selected. Press esc to go back.") + "\n")
		return
	}
	if m.loadingViews {
		b.WriteString(sectionStyle.Render(fmt.Sprintf("Loading views for #%d...", m.selectedProject.Number)) + "\n")
		return
	}
	if m.viewsErr != nil {
		b.WriteString(errorStyle.Render("View list failed: "+m.viewsErr.Error()) + "\n")
		b.WriteString(mutedStyle.Render("Press r to retry, esc to go back.") + "\n")
		return
	}
	b.WriteString(m.pickerHeading("Saved views", fmt.Sprintf("#%d %s", m.selectedProject.Number, m.selectedProject.Title)))
	b.WriteString("\n")
	for _, view := range m.views {
		if view.Layout == github.RoadmapLayout {
			b.WriteString(statusStyle.Render("Roadmap views are unsupported in this release.") + "\n")
			break
		}
	}
	if m.viewPickerNotice != "" {
		b.WriteString(statusStyle.Render(m.viewPickerNotice) + "\n")
	}
	b.WriteString(m.filterLine())
	views := m.filteredViews()
	if len(views) == 0 {
		b.WriteString(mutedStyle.Render("No matching saved views.") + "\n")
		return
	}
	for i, view := range views {
		label := fmt.Sprintf("#%-4d %-24s", view.Number, view.Name)
		if reason := m.boardViewReasons[view.Number]; reason != "" {
			label += "  (unsupported: " + reason + ")"
		}
		badge := layoutBadge(string(view.Layout))
		if view.Layout == github.RoadmapLayout {
			badge = readOnlyBadgeStyle.Render("UNSUPPORTED")
		}
		b.WriteString(m.pickerRow(i == m.cursor, label+" "+badge) + "\n")
	}
}

func (m Model) renderDiscoveryErrors(b *strings.Builder) {
	if len(m.discovery.OwnerErrors) > 0 {
		b.WriteString("\n" + errorStyle.Render("Owner errors") + "\n")
		for _, failure := range m.discovery.OwnerErrors {
			b.WriteString(mutedStyle.Render(fmt.Sprintf("  %s: %v", failure.Owner.Login, failure.Err)) + "\n")
		}
	}
	if m.discovery.MembershipError != nil {
		b.WriteString("\n" + statusStyle.Render(fmt.Sprintf("Organization discovery: %v", m.discovery.MembershipError)) + "\n")
	}
	if m.err != nil && len(m.discovery.Owners) > 0 {
		b.WriteString("\n" + statusStyle.Render(fmt.Sprintf("Warning: %v", m.err)) + "\n")
	}
}

func (m Model) filterLine() string {
	if m.filtering {
		return statusStyle.Render(fmt.Sprintf("Filter: %s_", m.filter)) + "\n"
	}
	if m.filter != "" {
		return mutedStyle.Render(fmt.Sprintf("Filter: %s", m.filter)) + "\n"
	}
	return ""
}

func (m Model) footerHints() string {
	if m.quitAfterSaves {
		return "Finishing saves before quitting · ctrl+c force quit"
	}
	if m.viewFilter != nil {
		if m.viewFilter.saving {
			return "saving view filter..."
		}
		if m.viewFilter.editing {
			return "type filter · enter preview · ctrl+u clear · esc cancel"
		}
		if !m.detailVisible && m.tableEditor == nil && m.issueMetadataEditor == nil && m.issueActionPending == nil && m.tableAction == nil && m.tableMove == nil && !m.filtering && !m.issueActionConfirm && !m.actionPreparing {
			return "FILTER PREVIEW · ctrl+s save to GitHub · ctrl+g discard · f edit · ? help"
		}
	}
	if m.actionPreparing {
		return "finding checkout · esc cancel" + m.debugHint()
	}
	if m.issueActionPending != nil && !m.filtering {
		if m.issueActionPending.blocked {
			return "issue outcome unknown · r check state · esc close/back · q quit" + m.debugHint()
		}
		return "saving issue action... · q quit" + m.debugHint()
	}
	if m.issueActionConfirm {
		return "enter confirm · esc cancel" + m.debugHint()
	}
	switch m.activeEditor() {
	case tableFieldInput:
		return "type to search · ↑/↓ choose · space toggle · enter select/save · esc cancel" + m.debugHint()
	case issueMetadataInput:
		return "type to search · ↑/↓ move · space toggle · enter save · esc cancel" + m.debugHint()
	}
	if m.isTable() && m.tableMove != nil {
		return "j/k choose group · enter move · esc cancel" + m.debugHint()
	}
	if m.tableAction != nil {
		switch m.tableAction.phase {
		case "confirm":
			return "enter confirm · esc cancel" + m.debugHint()
		case "saving", "reconciling":
			return "saving project item action... · v views · esc back · q quit" + m.debugHint()
		case "blocked":
			return "r retry readback · v views · esc back · q quit" + m.debugHint()
		}
	}
	if m.screen == screenBoard && m.detailVisible {
		if m.commentEditing {
			return commentKeyHints + m.debugHint()
		}
		if m.issueActionConfirm {
			return "enter confirm · esc cancel" + m.debugHint()
		}
		hints := "j/k scroll · f fields · o browser · esc close · q quit"
		if !m.isTimeline() && m.detail != nil && m.detail.Content != nil && m.detail.Content.Kind == "Issue" {
			hints = "j/k scroll · f fields · e project fields · l labels · a assignees · c comment · x close/reopen · esc close"
		}
		if m.detail != nil && m.detail.CommentsError != "" {
			hints += " · r retry comments"
		}
		return hints + m.debugHint()
	}
	switch m.screen {
	case screenOwnerPicker:
		return "j/k move · enter select · / filter · r refresh · ? help · q quit" + m.debugHint()
	case screenProjectPicker:
		return "j/k move · enter select · / filter · esc owners · r refresh · ? help · q quit" + m.debugHint()
	case screenViewPicker:
		return "j/k move · enter open · / filter · esc projects · p projects · r refresh · ? help · q quit" + m.debugHint()
	case screenBoard:
		if m.isTimeline() {
			return "j/k rows · h/l months · g today · enter details · / search · r refresh · o browser · v views · ? help · q quit" + m.debugHint()
		}
		labels := "t labels"
		for _, action := range m.customActions {
			if action.Key == "t" {
				labels = ". labels"
				break
			}
		}
		if m.isTable() {
			return "j/k rows · h/l expand · enter details · e fields · a assign · " + labels + " · x close/reopen · f filter · A archive · D remove · m group · ? help" + m.debugHint()
		}
		return "h/l lanes · j/k cards · H/L move · J/K reorder · e fields · a assign · " + labels + " · x close/reopen · f filter · A archive · D remove · ? help" + m.debugHint()
	default:
		return "Loading... q to quit"
	}
}

func (m Model) debugHint() string {
	if m.debug && !m.detailVisible {
		return " · F api"
	}
	return ""
}

func (m Model) helpText() string {
	debugKey := ""
	if m.debug {
		debugKey = "\n  F                 API inspector"
	}
	actions := m.customActionHelp()
	if actions != "" {
		actions += "\n\n"
	}
	return actions + "Navigation\n" +
		"  j/k or up/down    Move selection\n" +
		"  enter             Select or open details\n" +
		"  /                 Search loaded items (enter finishes, esc clears)\n" +
		"  f                 Edit view filter (enter previews)\n" +
		"  ctrl+s / ctrl+g   Save / discard filter preview\n" +
		"  esc/backspace     Go back\n" +
		"  p / v / r         Projects / views / refresh\n" +
		"  o                 Open in browser\n" +
		"  ? / q             Toggle help / quit" + debugKey + "\n\n" +
		m.layoutHelpText()
}

func (m Model) layoutHelpText() string {
	if m.isTimeline() {
		return "Timeline (read-only)\n" +
			"  j/k               Select rows\n" +
			"  h/l / g           Shift months / return to this month\n" +
			"  / / enter         Search loaded rows / open details\n" +
			"  f                 Toggle fields in details\n" +
			"  Saved display settings are unavailable."
	}
	detail := "\n\nIssue details\n" +
		"  e / l / a         Edit project fields / labels / assignees\n" +
		"  c                 Comment"
	if m.isTable() {
		return "Table\n" +
			"  j/k               Move rows\n" +
			"  l/right           Expand sub-issues\n" +
			"  h/left            Collapse or select parent\n" +
			"  space             Toggle expansion\n" +
			"  e / a / t (.)     Edit field / assignees / labels\n" +
			"  x                 Close or reopen issue (confirm first)\n" +
			"  A / D             Archive / remove from project (confirm first)\n" +
			"  m / J/K           Change group / reorder top-level rows\n" +
			"  Reordering requires position sorting; multi-select groups are read-only." + detail
	}
	return "Board\n" +
		"  h/l / j/k         Change lanes / cards\n" +
		"  H/L / J/K         Move / reorder cards\n" +
		"  e / a / t (.)     Edit field / assignees / labels\n" +
		"  x                 Close or reopen issue (confirm first)\n" +
		"  A / D             Archive / remove from project (confirm first)\n" +
		"  Moving and reordering require a writable, fully loaded view." + detail
}

func (m Model) apiInspector() string {
	source, ok := m.source.(interface{ APIStatus() github.APIStatus })
	if !ok {
		return "API inspector: request telemetry is unavailable for this client."
	}
	status := source.APIStatus()
	var breakdown map[string]int
	if ledger, ok := m.source.(interface{ Ledger() map[string]int }); ok {
		breakdown = ledger.Ledger()
	} else {
		breakdown = status.Breakdown
	}
	lines := []string{fmt.Sprintf("HTTP requests this run: %d", status.Requests)}
	if status.Remaining >= 0 {
		lines[0] += fmt.Sprintf(" · %d primary points left", status.Remaining)
	}
	if status.TotalCost > 0 {
		lines[0] += fmt.Sprintf(" · %d query points measured", status.TotalCost)
	}
	if timing := m.itemsTiming; timing.pages > 0 && m.screen == screenBoard {
		line := fmt.Sprintf("items: %d delivered batch(es) · first %s · batch wait %s · slowest batch %s",
			timing.pages, timing.first.Round(time.Millisecond), timing.fetch.Round(time.Millisecond), timing.slowest.Round(time.Millisecond))
		if timing.total > 0 {
			line += fmt.Sprintf(" · total %s", timing.total.Round(time.Millisecond))
		}
		lines = append(lines, line)
		if timing.telemetry != nil {
			stats := timing.telemetry.Snapshot()
			lines = append(lines, fmt.Sprintf("item HTTP: %d requests · %d cache hits · %d shared · %d bytes · queue %s · slowest request %s",
				stats.Requests, stats.CacheHits, stats.SharedReads, stats.ResponseBytes, stats.QueueWait.Round(time.Millisecond), stats.SlowestRequest.Round(time.Millisecond)))
			if stats.Restarts > 0 {
				lines = append(lines, fmt.Sprintf("item restarts: %d · %s", stats.Restarts, stats.RestartReason))
			}
		}
	}
	if !status.Reset.IsZero() {
		lines[0] += fmt.Sprintf(" · resets %s", status.Reset.Local().Format("15:04:05"))
	}
	if remaining := time.Until(status.Cooldown); remaining > 0 {
		lines = append(lines, fmt.Sprintf("cooldown: retry in %ds", int(remaining.Seconds())+1))
	}
	if status.Operation != "" {
		line := "last: " + status.Operation
		if status.Duration > 0 {
			line += fmt.Sprintf(" (%s)", status.Duration.Round(time.Millisecond))
		}
		if status.RequestID != "" {
			line += " · req " + status.RequestID
		}
		lines = append(lines, line)
	}
	if len(breakdown) == 0 {
		lines = append(lines, "no GraphQL/REST requests recorded yet")
		return "API inspector (A closes, fingerprints only — no titles or bodies):\n" + strings.Join(lines, "\n")
	}
	names := make([]string, 0, len(breakdown))
	for name := range breakdown {
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		if breakdown[names[i]] == breakdown[names[j]] {
			return names[i] < names[j]
		}
		return breakdown[names[i]] > breakdown[names[j]]
	})
	lines = append(lines, "by operation:")
	for _, name := range names {
		if cost := status.CostByOperation[name]; cost > 0 {
			lines = append(lines, fmt.Sprintf("  %4d req · %4d pts  %s", breakdown[name], cost, name))
		} else {
			lines = append(lines, fmt.Sprintf("  %4d req ·   n/a pts  %s", breakdown[name], name))
		}
	}
	if len(status.Recent) > 0 {
		recent := append([]string(nil), status.Recent...)
		for i, j := 0, len(recent)-1; i < j; i, j = i+1, j-1 {
			recent[i], recent[j] = recent[j], recent[i]
		}
		if len(recent) > 10 {
			recent = recent[:10]
		}
		lines = append(lines, "recent: "+strings.Join(recent, " → "))
	}
	return "API inspector (A closes, fingerprints only — no titles or bodies):\n" + strings.Join(lines, "\n")
}

type discoveryMsg struct {
	discovery  github.Discovery
	view       *github.View
	err        error
	generation uint64
}

type ownerProjectsMsg struct {
	owner      github.Owner
	projects   []github.Project
	err        error
	generation uint64
}

type viewsCacheEntry struct {
	views []github.ViewSummary
	at    time.Time
}

func viewsCacheKey(owner github.Owner, projectNumber int) string {
	return string(owner.Kind) + "/" + strings.ToLower(owner.Login) + "/" + strconv.Itoa(projectNumber)
}

func (m *Model) cachedViews(owner github.Owner, projectNumber int) ([]github.ViewSummary, bool) {
	if m.viewsCache == nil {
		return nil, false
	}
	entry, ok := m.viewsCache[viewsCacheKey(owner, projectNumber)]
	if !ok || time.Since(entry.at) > 5*time.Minute {
		return nil, false
	}
	return append([]github.ViewSummary(nil), entry.views...), true
}

func (m *Model) storeViews(owner github.Owner, projectNumber int, views []github.ViewSummary) {
	if m.viewsCache == nil {
		m.viewsCache = map[string]viewsCacheEntry{}
	}
	if len(m.viewsCache) >= 32 {
		m.viewsCache = map[string]viewsCacheEntry{}
	}
	m.viewsCache[viewsCacheKey(owner, projectNumber)] = viewsCacheEntry{views: append([]github.ViewSummary(nil), views...), at: time.Now()}
}

type viewsMsg struct {
	scope      pickerReadScope
	views      []github.ViewSummary
	err        error
	generation uint64
}

type viewDetailMsg struct {
	scope      pickerReadScope
	view       *github.View
	err        error
	generation uint64
}

type itemsLoadTiming struct {
	telemetry                    *github.BoardReadTelemetry
	started                      time.Time
	pages                        int
	first, fetch, slowest, total time.Duration
}

type itemsPageMsg struct {
	duration   time.Duration
	page       github.ItemsPage
	after      string
	reset      bool
	reader     github.BoardItemsReader
	err        error
	generation uint64
	scope      boardReadScope
}

type itemsLoadingTickMsg struct {
	generation uint64
}

type itemDetailMsg struct {
	streamComments bool
	itemID         string
	requestID      uint64
	detail         *github.ItemDetail
	err            error
	generation     uint64
	scope          boardReadScope
}

type itemDetailDebounceMsg struct {
	itemID     string
	requestID  uint64
	generation uint64
	scope      boardReadScope
}

type browserOpenMsg struct {
	generation uint64
	url        string
	fallback   bool
	err        error
}

type issueActionMsg struct {
	actionID uint64
	itemID   string
	err      error
}

func itemsLoadingTick(generation uint64) tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(time.Time) tea.Msg {
		return itemsLoadingTickMsg{generation: generation}
	})
}

func discover(source DiscoverySource, ctx context.Context, generation uint64) tea.Cmd {
	return func() tea.Msg {
		if source == nil {
			return discoveryMsg{err: fmt.Errorf("GitHub client is not configured"), generation: generation}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		discovery, err := source.Discover(ctx)
		return discoveryMsg{discovery: discovery, err: err, generation: generation}
	}
}

func resolveSelection(source DiscoverySource, ctx context.Context, selection Selection, generation uint64) tea.Cmd {
	return func() tea.Msg {
		resolver, ok := source.(DirectOwnerSource)
		if !ok {
			return discoveryMsg{err: fmt.Errorf("direct owner selection is not supported by this client"), generation: generation}
		}
		if ctx == nil {
			ctx = context.Background()
		}
		owner, projects, err := resolver.ResolveOwner(ctx, selection.OwnerLogin)
		if err != nil {
			return discoveryMsg{err: err, generation: generation}
		}
		discovery := github.Discovery{
			Viewer:   owner.Login,
			Owners:   []github.Owner{owner},
			Projects: map[string][]github.Project{owner.Login: projects},
		}
		if selection.ProjectNumber == 0 {
			return discoveryMsg{discovery: discovery, generation: generation}
		}
		projectFound := false
		for _, project := range projects {
			if project.Number == selection.ProjectNumber {
				projectFound = true
				break
			}
		}
		if !projectFound {
			return discoveryMsg{discovery: discovery, err: fmt.Errorf("project %d was not found for owner %q", selection.ProjectNumber, selection.OwnerLogin), generation: generation}
		}
		if selection.ViewNumber == 0 {
			return discoveryMsg{discovery: discovery, generation: generation}
		}
		loader, ok := source.(ViewSource)
		if !ok {
			return discoveryMsg{discovery: discovery, err: fmt.Errorf("view selection is not supported by this client"), generation: generation}
		}
		view, err := loader.OpenView(ctx, owner, selection.ProjectNumber, selection.ViewNumber)
		if err != nil {
			return discoveryMsg{discovery: discovery, err: err, generation: generation}
		}
		return discoveryMsg{discovery: discovery, view: &view, generation: generation}
	}
}

func (m *Model) clearDetail() {
	m.cancelDetailRead()
	m.clearCommentMention()
	m.commentEditing = false
	m.commentDraft = ""
	m.clearIssueMetadataEditor()
	if m.tableEditor != nil && m.tableEditor.detail {
		m.tableEditor = nil
	}
	m.detailVisible = false
	m.detailLoading = false
	m.detail = nil
	m.detailErr = nil
}
