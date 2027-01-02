package agents

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	tuidecl "github.com/yongjohnlee80/golib/tui/decl"

	"github.com/yongjohnlee80/autodoc/core/crew"
	"github.com/yongjohnlee80/autodoc/tui/feature"
)

// THE AGENT PROFILES — System › Agent profiles…: the profiles, each a name and a command, the
// default marked; Add…, Edit…, Make default, Use and Remove…. A refused save opens the form again,
// saying why. The form sets a profile's kind too: the command's, or a CLI's by name (agentKinds).

// openAgentProfiles lists the profiles and opens the dialog.
func (h *Agents) OpenAgentProfiles() {
	h.listAgents()
	h.c.Open("agentProfiles")
}

// listAgents shows the profiles, the default marked, and keeps the cursor on a row that exists.
func (h *Agents) listAgents() {
	profiles, def := h.Profiles(), h.DefaultProfile()
	rows := make([]feature.RowOf, len(profiles))
	for i, a := range profiles {
		mark := ""
		if a.Codename == def {
			mark = "●"
		}
		if instance := h.instances[a.Codename]; instance != nil && instance.running {
			mark += "▶"
		}
		rows[i] = feature.RowOf{"key": a.Codename, "default": mark, "name": a.Name, "codename": a.Codename,
			"command": a.Command}
	}
	h.agentRows.Reset(rows)
	switch {
	case len(rows) == 0:
		h.c.Set("App.agentProfilesStatus", h.c.Tr("autodoc.text.agentprofiles.no_profiles_yet_add_one_a_name_and_the_command_t"))
	case def == "":
		h.c.Set("App.agentProfilesStatus", h.c.Tr("autodoc.text.agentprofiles.make_default_marks_the_one_spc_g_opens"))
	default:
		label := def
		if p, ok := h.Profile(def); ok {
			label = p.Name
		}
		h.c.Set("App.agentProfilesStatus", h.c.Trf("autodoc.text.agentprofiles.spc_g_opens_root_and_workspace_in_a_command_are", label))
	}
}

func (h *Agents) agentAt(i int) (AgentProfile, bool) {
	profiles := h.Profiles()
	if i < 0 || i >= len(profiles) {
		return AgentProfile{}, false
	}
	return profiles[i], true
}

// keepAgents writes the profiles and the default, and lists them again.
func (h *Agents) keepAgents(agents []AgentProfile, def string) {
	h.c.SetPref(PrefAgentProfiles, AgentProfilesJSON(agents))
	if def != h.c.Prefs().Value(PrefAgentDefaultCodename) {
		h.c.SetPref(PrefAgentDefaultCodename, def)
	}
	// Keep a legacy label mirror for old readers. The identity preference above
	// is authoritative, including an explicit empty default.
	label := ""
	for _, p := range agents {
		if p.Codename == def {
			label = p.Name
			break
		}
	}
	if label != h.c.Prefs().Value(prefAgentDefault) {
		h.c.SetPref(prefAgentDefault, label)
	}
	h.listAgents()
}

// startAddAgent and startEditAgent open the form, empty or on profile i.
func (h *Agents) StartAddAgent() {
	h.editingAgent = ""
	h.editingAgentProfile = nil
	h.fillAgentForm(h.c.Tr("autodoc.text.agentprofiles.add_an_agent_profile"), AgentProfile{})
}

func (h *Agents) StartEditAgent(i int) {
	a, ok := h.agentAt(i)
	if !ok {
		return
	}
	h.editingAgent = a.Codename
	h.editingAgentProfile = &a
	h.fillAgentForm(h.c.Trf("autodoc.text.agentprofiles.edit", a.Name), a)
}

func (h *Agents) fillAgentForm(title string, a AgentProfile) {
	h.c.Set("App.agentFormTitle", title)
	h.c.Set("App.agentFormError", "")
	h.c.SetFormText("App.agentName", a.Name)
	h.c.SetFormText("App.agentCodename", a.Codename)
	h.c.SetFormText("App.agentCommand", a.Command)
	h.c.SetFormText("App.agentEnv", formatProfileEnv(a.Env))
	h.formKind = a.Kind
	h.setFormWrites(!a.NoWorkspaceWrites)
	h.kindList().Reset(h.kindChoices())
	h.c.Set("App.agentKindIndex", -1) // moved away first, so the same row twice still moves it
	h.c.Set("App.agentKindIndex", max(slices.Index(agentKinds, a.Kind), 0))
	h.c.Open("agentEdit")
}

// kindList is the form's dropdown of kinds (agentKinds): one model, its rows reset as the form opens.
func (h *Agents) kindList() *tuidecl.ListModel {
	if h.kindRows == nil {
		h.kindRows = tuidecl.NewListModel("key", "label")
	}
	return h.kindRows
}

// kindChoices are the dropdown's rows, agentKinds' order: the command's first, then each CLI by name.
func (h *Agents) kindChoices() []feature.RowOf {
	rows := make([]feature.RowOf, len(agentKinds))
	for i, k := range agentKinds {
		label := agentKindLabel(k)
		if k == "" {
			label = h.c.Tr("autodoc.text.agentprofiles.kind_from_the_command")
		}
		rows[i] = feature.RowOf{"key": k, "label": label}
	}
	return rows
}

// agentKindLabel is a kind's name as the form shows it, "" for the command's.
func agentKindLabel(kind string) string {
	return map[string]string{crew.KindClaude: "Claude Code", crew.KindCodex: "Codex", crew.KindAgy: "Antigravity",
		crew.KindOpenCode: "OpenCode"}[kind]
}

// agentKindPicked is the form's dropdown at row i: the kind its Save keeps.
func (h *Agents) agentKindPicked(i int) {
	if i >= 0 && i < len(agentKinds) {
		h.formKind = agentKinds[i]
	}
}

// toggleAgentWrites is the form's tick "may write in the workspace", which its Save keeps.
func (h *Agents) toggleAgentWrites() { h.setFormWrites(h.formNoWrites) }

func (h *Agents) setFormWrites(writes bool) {
	h.formNoWrites = !writes
	h.c.Set("App.agentWrites", writes)
}

// agentKindChosen is the form's dropdown at row i (App.agentKindPicked), with the name and command
// its fields hold: choosing a kind is enough to add an agent. A kind's CLI is its command (claude,
// codex, agy, opencode), so an empty command, or the one the last choice filled in, becomes the
// chosen kind's; an empty name, or the last choice's, becomes the kind's name. What the user typed
// is never replaced.
func (h *Agents) agentKindChosen(i int, name, command string) {
	was := h.formKind
	h.agentKindPicked(i)
	kind := h.formKind
	if kind == "" || kind == was {
		return
	}
	if c := strings.TrimSpace(command); c == "" || (was != "" && c == was) {
		h.c.SetFormText("App.agentCommand", kind)
	}
	if n := strings.TrimSpace(name); n == "" || (was != "" && n == agentKindLabel(was)) {
		h.c.SetFormText("App.agentName", agentKindLabel(kind))
	}
}

// saveAgent keeps the selected profile's identity when a legacy caller edits its label.
func (h *Agents) SaveAgent(name, command string) {
	codename := ""
	if p, ok := h.Profile(h.editingAgent); ok {
		codename = p.Codename
	}
	h.SaveAgentProfile(name, command, codename)
}

// saveAgentProfile is App.saveAgentProfile, a caller that names no env or kind: the edited profile
// keeps its own.
func (h *Agents) SaveAgentProfile(name, command, codename string) {
	env, kind := "", ""
	if p, ok := h.Profile(h.editingAgent); ok && h.editingAgent != "" {
		env, kind = formatProfileEnv(p.Env), p.Kind
		h.formNoWrites = p.NoWorkspaceWrites
	}
	h.StoreAgentProfile(name, command, codename, env, kind)
}

// saveAgentProfileWithEnv is the profile form's Save (App.saveAgentProfileWithEnv), with the kind its
// dropdown is at: storeAgentProfile, its answer read by nothing, since a refusal has already reopened
// the form with its reason.
func (h *Agents) saveAgentProfileWithEnv(name, command, codename, env string) {
	h.StoreAgentProfile(name, command, codename, env, h.formKind)
}

// storeAgentProfile is the form's save, including the explicit stable identity, the env as the
// form's field has it (parseProfileEnv) and the kind (agentKinds: one it doesn't know is refused).
// It returns the profile it stored and true, or false when it refused: the one save path, the form's
// and the agent setup's (agentsetup.go), so both share every validation and neither infers success.
func (h *Agents) StoreAgentProfile(name, command, codename, envText, kind string) (AgentProfile, bool) {
	name, command = strings.TrimSpace(name), strings.TrimSpace(command)
	codename = strings.TrimSpace(codename)
	if kind != "" && slices.Contains(agentKinds, kind) { // a kind chosen is enough: its CLI and its name
		if command == "" {
			command = kind
		}
		if name == "" {
			name = agentKindLabel(kind)
		}
	}
	if codename == "" {
		codename = agentCodename(name)
	}
	refuse := func(why string) (AgentProfile, bool) {
		h.c.Set("App.agentFormError", h.c.Trf("autodoc.text.agentprofiles.not_saved", why))
		h.c.Open("agentEdit")
		return AgentProfile{}, false
	}
	if name == "" || command == "" {
		return refuse(h.c.Tr("autodoc.text.agentprofiles.a_profile_is_a_name_and_the_command_that_starts"))
	}
	if !validAgentCodename(codename) {
		return refuse(h.c.Tr("autodoc.text.agentprofiles.codename_needs_lower_case_letters_or_digits_sepa"))
	}
	env, err := parseProfileEnv(envText)
	if err != nil {
		return refuse(h.envRefusal(err))
	}
	if !slices.Contains(agentKinds, kind) {
		return refuse(h.c.Trf("autodoc.text.agentprofiles.not_a_kind", kind))
	}
	agents := h.Profiles()
	at := slices.IndexFunc(agents, func(a AgentProfile) bool { return a.Codename == h.editingAgent })
	// A name is one agent's: its tab and every list go by it. Two that share one from before keep it
	// until one is renamed. It is asked before the codename, which is made from it when none was typed.
	if at < 0 || !sameName(agents[at].Name, name) {
		if other, taken := h.nameTaken(name, h.editingAgent); taken {
			return refuse(h.c.Trf("autodoc.text.agentprofiles.name_taken_by", other.Name, other.Codename))
		}
	}
	for i, a := range agents {
		if i != at && a.Codename == codename {
			return refuse(h.c.Trf("autodoc.text.agentprofiles.codename_taken_by", a.Name))
		}
	}
	if h.editingAgent != "" && (at < 0 || (h.editingAgentProfile != nil && !agents[at].Same(*h.editingAgentProfile))) {
		return refuse(h.c.Tr("autodoc.text.agentprofiles.the_agent_profile_changed_open_it_again_before_s"))
	}
	if at >= 0 {
		if instance := h.instances[agents[at].Codename]; instance != nil && codename != agents[at].Codename {
			return refuse(h.c.Tr("autodoc.text.agentprofiles.stop_the_running_agent_before_changing_its_coden"))
		}
	}
	if instance := h.instances[codename]; instance != nil && (at < 0 || agents[at].Codename != codename) {
		return refuse(h.c.Tr("autodoc.text.agentprofiles.codename_held_by_a_running_agent"))
	}
	def := h.DefaultProfile()
	stored := AgentProfile{Name: name, Command: command, Codename: codename, Kind: kind, Env: env, NoWorkspaceWrites: h.formNoWrites}
	if at >= 0 {
		if def == agents[at].Codename {
			def = codename
		}
		agents[at] = stored
	} else {
		agents = append(agents, stored)
		if def == "" {
			def = codename
		}
	}
	h.keepAgents(agents, def)
	h.editingAgent, h.editingAgentProfile, h.formKind, h.formNoWrites = "", nil, "", false
	h.c.Say(h.c.Trf("autodoc.text.agentprofiles.saved_the_agent_profile", name))
	return stored, true
}

// nameTaken is the agent other than codename that has name: one of the profiles, or one that runs and
// whose tab still says the name it was started with.
func (h *Agents) nameTaken(name, codename string) (AgentProfile, bool) {
	for _, p := range h.Profiles() {
		if p.Codename != codename && sameName(p.Name, name) {
			return p, true
		}
	}
	for _, code := range h.instanceOrder {
		if i := h.instances[code]; i != nil && code != codename && sameName(i.profile.Name, name) {
			return i.profile, true
		}
	}
	return AgentProfile{}, false
}

// envRefusal is why the form's env field was refused (parseProfileEnv), in the catalog's language.
func (h *Agents) envRefusal(err error) string {
	var e *envError
	switch {
	case !errors.As(err, &e):
		return err.Error()
	case errors.Is(err, errEnvKeyReserved):
		return h.c.Trf("autodoc.text.agentprofiles.env_key_is_autodocs_own", e.word)
	case errors.Is(err, errEnvKeyTwice):
		return h.c.Trf("autodoc.text.agentprofiles.env_key_set_twice", e.word)
	default:
		return h.c.Trf("autodoc.text.agentprofiles.env_word_is_not_name_value", e.word)
	}
}

// removeAgent asks about the profile at i. The answer holds that profile, not
// the row: a list refresh or a changed selection cannot remove a different one.
func (h *Agents) RemoveAgent(i int) {
	a, ok := h.agentAt(i)
	if !ok {
		return
	}
	h.c.Ask(feature.Question{
		Title: h.c.Tr("autodoc.question.agentprofiles.remove_the_agent_profile"),
		Text:  h.c.Trf("autodoc.question.agentprofiles.remove_the_saved_profile", strconv.Quote(a.Name)),
		Yes:   h.c.Tr("autodoc.question.agentprofiles.yes_remove_it"),
		OnYes: func() { h.RemoveAgentConfirmed(a) },
	})
}

// removeAgentConfirmed removes the exact profile the question named. A profile
// edited or removed while the card was open needs a new question.
func (h *Agents) RemoveAgentConfirmed(a AgentProfile) {
	profiles := h.Profiles()
	i := slices.IndexFunc(profiles, a.Same)
	if i < 0 {
		h.c.Say(h.c.Tr("autodoc.text.agentprofiles.the_agent_profile_changed_ask_to_remove_it_again"))
		return
	}
	agents := append(append([]AgentProfile(nil), profiles[:i]...), profiles[i+1:]...)
	def := h.DefaultProfile()
	if def == a.Codename {
		def = ""
	}
	h.keepAgents(agents, def)
	h.c.Say(h.c.Trf("autodoc.text.agentprofiles.removed_the_agent_profile", a.Name))
}

// makeAgentDefault marks profile i the one SPC g opens.
func (h *Agents) MakeAgentDefault(i int) {
	a, ok := h.agentAt(i)
	if !ok {
		return
	}
	h.keepAgents(h.Profiles(), a.Codename)
	h.c.Say(h.c.Trf("autodoc.text.agentprofiles.spc_g_opens", a.Name))
}

// useAgent starts or selects profile i without stopping other profiles.
func (h *Agents) UseAgent(i int) {
	a, ok := h.agentAt(i)
	if !ok {
		return
	}
	h.c.Close("agentProfiles")
	h.useProfile(a)
}

// useProfile goes to a's tab while it runs, and starts it otherwise: the dialog's Use and the
// strip's +.
func (h *Agents) useProfile(a AgentProfile) {
	// the terminal panel may have been rebuilt since the dialog listed it: an instance of the old
	// parent is retired here, never selected by its old tab on the new one
	h.syncInstances()
	if instance := h.instances[a.Codename]; instance != nil && instance.running {
		h.c.OpenDrawer("agent")
		h.c.Keep(h.selectInstance(instance))
		return
	}
	h.startAgent(a)
}

// switchAgentConfirmed stops the agent running and starts the one asked for.
func (h *Agents) switchAgentConfirmed() {
	a, ok := h.Profile(h.switchingAgent)
	if !ok {
		return
	}
	h.c.Close("agentProfiles")
	h.startAgent(a)
}
