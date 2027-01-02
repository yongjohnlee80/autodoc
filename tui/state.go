package tui

import (
	"path/filepath"

	"github.com/yongjohnlee80/autodoc/internal/procenv"
	"github.com/yongjohnlee80/autodoc/internal/userdirs"
	"github.com/yongjohnlee80/autodoc/tui/feature"
	"github.com/yongjohnlee80/golib/tui/widget/editor"
)

// THE APP SINGLETON'S STATE — what the document reads.
//
// Each is a SOURCE, so changing one repaints exactly the bindings that read it. The host changes
// them only through set, so what the screen says and what the host knows cannot drift apart.

func (h *Host) state() map[string]any {
	st := map[string]any{
		"App.status":             "",
		"App.statusLeft":         "NORMAL  autodoc [connecting]",
		"App.statusCenter":       "",
		"App.mismatchQuestion":   "",
		"App.canRestartMismatch": false,
		"App.isProduct":          h.product != nil, // another program than AutoDoc (product.go)
		"App.productTitle":       h.product.title(),
		// the registration restart's question (registrations.go)
		"App.registrationQuestion":    "",
		"App.canRestartRegistrations": false,
		"App.pageWidth":               defaultRuler + 2, // the ruler, the border, and the gutter (syncPageWidth)
		// semantic search's mark: shown once a status poll answers (progress.go)
		"App.semanticMark":   "",
		"App.semanticDot":    "default",
		"App.semanticLabel":  "",
		"App.semanticDetail": "",
		"App.searchTitle":    h.tr("autodoc.text.state.search"), // with semantic search's state once a poll answers
		"App.searchText":     "",                                // the search field's words: set to clear them (clearSearch)
		"App.searchStatus":   "",                                // the line under the field: blank, or what a search is waiting on (searchpick.go)
		// the search's stages' boxes (stages.go)
		"App.stageLexical":       true,
		"App.stageSemantic":      true,
		"App.stageSemanticShown": false,
		"App.searchSetupShown":   false, // semantic search is off: the picker offers Set up… (embedsetup.go)
		"App.stageRerank":        true,
		"App.stageRerankText":    h.tr("autodoc.text.state.rerank"),
		"App.stageRerankShown":   false,

		// the Plugins menu (plugins.go)
		"App.fileTitle":          untitled,
		"App.splitMany":          false, // two splits or more (splits.go)
		"App.diagramTextShown":   true,
		"App.diagramImageShown":  false,
		"App.diagramNativeShown": false,
		"App.diagramDrawn":       false, // an image or a native drawing: the Zoom buttons show
		"App.diagramText":        "",
		"App.diagramHelp":        "",
		"App.wsProviders":        h.wsProviders,
		"App.wsProviderIndex":    0,
		"App.diagnosticsShown":   false,
		"App.diagnosticsLine":    "",
		"App.syntaxDefinition":   "Markdown",

		// the search picker
		"App.hits":                  h.searchPick.List.Model(),
		"App.hitsTitle":             h.tr("autodoc.text.state.hits"),
		"App.searchPreviewTitle":    "",
		"App.searchPreviewText":     "",
		"App.searchPreviewRendered": false,
		"App.searchPreviewAt":       0,
		// the open picker
		"App.pickerRows":          h.openPick.List.Model(),
		"App.openField":           "",
		"App.bufferRows":          h.bufferPick.List.Model(),
		"App.buffersField":        "",
		"App.buffersPreviewTitle": "",
		"App.buffersPreviewText":  "",
		"App.buffersPreviewAt":    0,
		"App.widgetRows":          h.widgetRows.Model(),
		"App.dock":                h.dockRows.Model(),
		"App.widgetIndex":         0,
		"App.pickerStatus":        h.tr("autodoc.text.state.files"),
		"App.openPreviewTitle":    "",
		"App.openPreviewText":     "",
		"App.openPreviewAt":       0,
		// the new-file picker
		"App.newFiles":        h.newPick.List.Model(),
		"App.newFilePath":     "",
		"App.newPreviewTitle": "",
		"App.newPreviewText":  "",
		"App.newPreviewAt":    0,

		// the leader card

		// the editor's preferences
		"App.languages":     feature.Choices(languageLabels()...),
		"App.themes":        feature.Choices(h.themeLabels()...),
		"App.userThemes":    h.userThemeRows(),
		"App.builtinThemes": h.builtinThemeRows(),
		"App.prefsError":    "",
		// the notifications' history (notify.go), and the Vim keys' card
		// find in a pane (find.go)
		"App.findTitle": h.tr("autodoc.text.state.find"),
		"App.findError": "",
		"App.lastFind":  "",
		// the workspace's models and their vectors (vectors.go)
		"App.vectors":         h.vectors.Model(),
		"App.vectorsTitle":    h.tr("autodoc.text.state.vectors"),
		"App.vectorsStatus":   "",
		"App.vectorsRefusals": "",

		// the workspace settings (settings.go): one dialog, Edit and Advanced, for an edit and an add
		"App.home":                    homeDir(h.seams.env),
		"App.browseFolder":            homeDir(h.seams.env),
		"App.settingsHelp":            "",
		"App.settingsTab":             0,
		"App.settingsAdding":          false,
		"App.kbTypes":                 h.kbTypes,
		"App.kbTypeIndex":             0,
		"App.kbTypeSummary":           "",
		"App.kbTypeCustomShown":       false,
		"App.settingsRootLine":        "",
		"App.settingsName":            "",
		"App.settingsRoot":            "",
		"App.settingsSchema":          "",
		"App.settingsSchemaState":     "",
		"App.settingsTexts":           "",
		"App.settingsCode":            "",
		"App.settingsDocs":            "",
		"App.settingsDocsOffered":     false,
		"App.settingsDocsLabel":       "",
		"App.settingsCodeOffered":     false,
		"App.settingsTextsNote":       "",
		"App.settingsTextsNoted":      false,
		"App.settingsCodeLabel":       "",
		"App.settingsInclude":         "",
		"App.settingsExclude":         "",
		"App.settingsMdIndex":         0,
		"App.settingsTxtIndex":        0,
		"App.settingsYamlIndex":       0,
		"App.settingsSection":         "",
		"App.settingsPolicyIndex":     0,
		"App.settingsProviderState":   "",
		"App.databasesShown":          false,
		"App.settingsDestIndex":       0,
		"App.settingsDestDSN":         "",
		"App.settingsDestSchema":      "",
		"App.settingsDestState":       "",
		"App.settingsVectorIndex":     0,
		"App.settingsSourceIndex":     0,
		"App.settingsSrcDSN":          "",
		"App.settingsSrcSchema":       "",
		"App.settingsSourceState":     "",
		"App.settingsViewArgs":        "",
		"App.settingsGraphOnly":       "",
		"App.settingsTodoSearchIndex": 0,
		"App.settingsTodoNote":        "",
		"App.settingsTodoNoted":       false,

		"App.unsavedQuestion":  "",
		"App.recoveryQuestion": "",
		"App.htmlOpenQuestion": "",
		"App.conflictQuestion": "",
		"App.compareTitle":     "",
		"App.quitQuestion":     "The file has unsaved changes. Quit, and lose them?",
		"App.workspaces":       h.workspaces.Model(),

		"App.managed":        h.managed.Model(),
		"App.managerDetail":  "",
		"App.managerIndex":   0,
		"App.workspaceIndex": 0,

		"App.helpText":      helpText(h.keys, nil, nil), // the commands follow once attached (commandsChanged)
		"App.tutorialTitle": "", "App.tutorialText": "", "App.tutorialNextText": "&Next",
		"App.gui":           h.gui,
		"App.cellFonts":     h.cellFontModel,
		"App.terminalFonts": h.termFontModel,
		"App.proseFonts":    h.proseFontModel,
		"App.fontSizes":     feature.Choices(fontSizeLabels()...),
		"App.agentScales":   feature.Choices(feature.PercentLabels(feature.AgentScales)...),
		"App.zoomSteps":     feature.Choices(zoomLabels()...),
		"App.cellFontIndex": 0, "App.proseFontIndex": 0, "App.terminalFontIndex": 0, "App.terminalLookNote": "",
	}
	for k, v := range h.cardState() {
		st[k] = v
	}
	for k, v := range h.choiceState() { // in the UI's language (language.go)
		st[k] = v
	}
	for k, v := range h.languageState() {
		st[k] = v
	}
	for _, k := range []string{"App.settingsTitle", "App.arrangeTitle", "App.managerHelp", "App.fileNameError"} {
		st[k] = "" // each dialog's opener composes it (languageState)
	}
	for k, v := range h.aboutState() {
		st[k] = v
	}
	for k, v := range prefState(h.prefs) {
		st[k] = v
	}
	st["App.statusShown"] = h.statusShown()
	for _, sp := range h.splits[1:] { // the other splits' own start as the first's
		for _, name := range splitSources {
			st[sp.source(name)] = st["App."+name]
		}
	}
	return st
}

// languageState is the text state starts with that nothing replaces, in the UI's language: a switch
// sets it again (languageChanged). A dialog whose opener composes its text (the HTML preview's
// title, Arrange's, the settings', the manager's help, the file name's note) starts with none, so a
// switch never resets an open one's.
func (h *Host) languageState() map[string]any {
	return map[string]any{
		"App.diagramTitle": h.tr("autodoc.text.state.mermaid_preview"),
		"App.aboutText":    h.aboutTextNow(),
		"App.aboutLog":     h.aboutLog(),
	}
}

// homeDir is where the folder picker starts: the home directory (env's, nil for AutoDoc's own),
// or, when no home is known, the root of the volume the temporary folder is on: "/" on Unix, a
// drive's root on Windows (C:\), which the dialogs' drive source opens where it refuses "/".
func homeDir(env procenv.Env) string {
	if d, err := userdirs.Home(env); err == nil {
		return d
	}
	return filepath.VolumeName(userdirs.Temp(env)) + string(filepath.Separator)
}

// set publishes one source; a failure is kept for Run.
func (h *Host) set(name string, v any) { h.record(h.p.Set(name, v)) }

// setField is the host's form fields written as a feature's are (endpoints.go: setField).
func (h *Host) setField(name, text string) { feature.SetField(core{h}, name, text) }

// setWhere is the status line's left: the editor's mode, then where the TUI is attached. While
// Insert's (or Replace's) Ctrl+O runs its one Normal-mode command, the mode is (INSERT) or
// (REPLACE), as Vim's -- (insert) --.
func (h *Host) setWhere(where string) {
	h.where = where
	mode := h.core.Mode().String()
	switch h.core.OneShotMode() {
	case editor.ModeInsert:
		mode = "(INSERT)"
	case editor.ModeReplace:
		mode = "(REPLACE)"
	}
	if h.sessionName != "" {
		where = h.sessionName + "  " + where
	}
	h.set("App.statusLeft", mode+"  "+where)
}

// declares is whether the layout has a node with this id.
func (h *Host) declares(id string) bool { _, ok := h.p.Find(id); return ok }

// open opens a dialog the layout declares, by id.
// Every dialog opened or closed here supersedes a manager dialog whose fresh read is still on its
// way (withCurrent): the user has gone elsewhere, and the late answer must not pull them back.
// Another program's layout has the dialogs it wants: one it leaves out is not opened (product.go).
func (h *Host) open(id string) {
	h.dialogSeq++
	if h.product != nil && !h.declares(id) {
		return
	}
	h.keep(h.p.Call(id, "open"))
}

// closeDialog closes a dialog the layout declares, by id.
func (h *Host) closeDialog(id string) {
	h.dialogSeq++
	if h.product != nil && !h.declares(id) {
		return
	}
	h.keep(h.p.Call(id, "close"))
}

// managerClosed is the workspace manager dismissed by its own Close or Esc: a dialog it asked for,
// still reading, does not open over whatever is beneath.
func (h *Host) managerClosed() { h.dialogSeq++ }
