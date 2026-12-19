package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"connectrpc.com/connect"
	pb "github.com/Lewin671/remote-agent/gen/remoteagent/v1"
	"github.com/Lewin671/remote-agent/internal/daemon"
	"github.com/Lewin671/remote-agent/internal/i18n"
)

func runSessionModel(args []string) error {
	if isHelpArg(args) {
		os.Stdout.WriteString(i18n.NewSessionCliModelHelp(cliLocale))
		return nil
	}
	if len(args) == 2 {
		args = append(args, "")
	}
	if err := needArgs(args, 3, "session model ID MODEL [EFFORT]"); err != nil {
		return err
	}
	_, err := dial().SetModel(context.Background(), connect.NewRequest(&pb.SetModelRequest{SessionId: args[0], Model: args[1], Effort: args[2]}))
	if err != nil {
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			if s, getErr := getSession(args[0]); getErr == nil && s.Agent == pb.Agent_AGENT_ANTIGRAVITY {
				return errors.New(i18n.NewSessionCliAgyModelAtLaunch(cliLocale, args[1]))
			}
		}
		return explain(err)
	}
	return nil
}

type agentModelsSummary struct {
	Agent           string           `json:"agent"`
	Name            string           `json:"name"`
	DefaultModel    string           `json:"defaultModel,omitempty"`
	MachineDefaults *machineDefaults `json:"machineDefaults,omitempty"`
	Models          []modelEntryJSON `json:"models"`
}

type machineDefaults struct {
	Model        string                     `json:"model,omitempty"`
	Effort       string                     `json:"effort,omitempty"`
	Mode         string                     `json:"mode,omitempty"`
	Orchestrator *orchestratorSelectionJSON `json:"orchestrator,omitempty"`
}

type orchestratorSelectionJSON struct {
	PlannerModel   string `json:"plannerModel,omitempty"`
	PlannerEffort  string `json:"plannerEffort,omitempty"`
	ExecutorModel  string `json:"executorModel,omitempty"`
	ExecutorEffort string `json:"executorEffort,omitempty"`
}

type orchestratorRoleModelJSON struct {
	Slug          string   `json:"slug"`
	DisplayName   string   `json:"displayName,omitempty"`
	Efforts       []string `json:"efforts,omitempty"`
	DefaultEffort string   `json:"defaultEffort,omitempty"`
}

type orchestratorPresetJSON struct {
	Slug        string `json:"slug"`
	DisplayName string `json:"displayName,omitempty"`
	ShortName   string `json:"shortName,omitempty"`
}

type orchestratorInfoJSON struct {
	Mode                  string                      `json:"mode"`
	LaunchSlug            string                      `json:"launchSlug,omitempty"`
	Planners              []orchestratorRoleModelJSON `json:"planners,omitempty"`
	Executors             []orchestratorRoleModelJSON `json:"executors,omitempty"`
	DefaultPlannerModel   string                      `json:"defaultPlannerModel,omitempty"`
	DefaultPlannerEffort  string                      `json:"defaultPlannerEffort,omitempty"`
	DefaultExecutorModel  string                      `json:"defaultExecutorModel,omitempty"`
	DefaultExecutorEffort string                      `json:"defaultExecutorEffort,omitempty"`
	Presets               []orchestratorPresetJSON    `json:"presets,omitempty"`
	DefaultPresetSlug     string                      `json:"defaultPresetSlug,omitempty"`
	FixedPlannerLabel     string                      `json:"fixedPlannerLabel,omitempty"`
	FixedExecutorLabel    string                      `json:"fixedExecutorLabel,omitempty"`
}

type modelEntryJSON struct {
	Slug            string                `json:"slug"`
	DisplayName     string                `json:"displayName,omitempty"`
	Efforts         []string              `json:"efforts,omitempty"`
	DefaultEffort   string                `json:"defaultEffort,omitempty"`
	ContextWindow   int64                 `json:"contextWindow,omitempty"`
	AutoUnavailable bool                  `json:"autoUnavailable,omitempty"`
	Orchestrator    *orchestratorInfoJSON `json:"orchestrator,omitempty"`
}

func runModels(args []string) error {
	if isHelpArg(args) {
		os.Stdout.WriteString(i18n.NewSessionCliModelsHelp(cliLocale, strings.Join(daemon.AgentIDs(), "|")))
		return nil
	}
	fs := flag.NewFlagSet("models", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "print models as JSON")
	var pos []string
	for len(args) > 0 {
		if strings.HasPrefix(args[0], "-") {
			if err := fs.Parse(args); err != nil {
				if errors.Is(err, flag.ErrHelp) {
					os.Stdout.WriteString(i18n.NewSessionCliModelsHelp(cliLocale, strings.Join(daemon.AgentIDs(), "|")))
					return nil
				}
				return err
			}
			args = fs.Args()
			continue
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
	if len(pos) > 1 {
		return errors.New(i18n.NewSessionCliUnexpectedArgs(cliLocale))
	}
	var specs []daemon.AgentSpec
	explicit := len(pos) == 1
	if explicit {
		spec, ok := daemon.FindAgent(pos[0])
		if !ok {
			allowed := allowedAgentNames()
			return errors.New(i18n.NewSessionCliUnknownAgent(cliLocale, allowed, pos[0]))
		}
		specs = []daemon.AgentSpec{spec}
	} else {
		specs = daemon.RegisteredAgents
	}
	c := dial()
	var st *pb.DaemonSettings
	if stResp, err := c.GetSettings(context.Background(), connect.NewRequest(&pb.GetSettingsRequest{})); err == nil {
		st = stResp.Msg.Settings
	}
	var summaries []agentModelsSummary
	for _, spec := range specs {
		if !explicit && st != nil && slices.Contains(st.DisabledAgents, spec.Kind) {
			continue
		}
		res, err := c.ListModels(context.Background(), connect.NewRequest(&pb.ListModelsRequest{Agent: spec.Kind}))
		if err != nil {
			if explicit {
				return explain(err)
			}
			continue
		}
		summaries = append(summaries, buildAgentModelsSummary(spec, res.Msg, st))
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if explicit && len(summaries) == 1 {
			return enc.Encode(summaries[0])
		}
		return enc.Encode(summaries)
	}
	return writeModelsTables(os.Stdout, summaries)
}

func buildOrchestratorSelectionJSON(sel *pb.OrchestratorSelection) *orchestratorSelectionJSON {
	if sel == nil {
		return nil
	}
	if sel.PlannerModel == "" && sel.PlannerEffort == "" && sel.ExecutorModel == "" && sel.ExecutorEffort == "" {
		return nil
	}
	return &orchestratorSelectionJSON{
		PlannerModel:   sel.PlannerModel,
		PlannerEffort:  sel.PlannerEffort,
		ExecutorModel:  sel.ExecutorModel,
		ExecutorEffort: sel.ExecutorEffort,
	}
}

func orchestratorModeName(m pb.OrchestratorMode) string {
	return strings.ToLower(strings.TrimPrefix(m.String(), "ORCHESTRATOR_MODE_"))
}

func buildOrchestratorInfoJSON(info *pb.OrchestratorInfo) *orchestratorInfoJSON {
	if info == nil {
		return nil
	}
	out := &orchestratorInfoJSON{
		Mode:                  orchestratorModeName(info.Mode),
		LaunchSlug:            info.LaunchSlug,
		DefaultPlannerModel:   info.DefaultPlannerModel,
		DefaultPlannerEffort:  info.DefaultPlannerEffort,
		DefaultExecutorModel:  info.DefaultExecutorModel,
		DefaultExecutorEffort: info.DefaultExecutorEffort,
		DefaultPresetSlug:     info.DefaultPresetSlug,
		FixedPlannerLabel:     info.FixedPlannerLabel,
		FixedExecutorLabel:    info.FixedExecutorLabel,
	}
	for _, r := range info.Planners {
		out.Planners = append(out.Planners, orchestratorRoleModelJSON{
			Slug:          r.Slug,
			DisplayName:   r.DisplayName,
			Efforts:       r.Efforts,
			DefaultEffort: r.DefaultEffort,
		})
	}
	for _, r := range info.Executors {
		out.Executors = append(out.Executors, orchestratorRoleModelJSON{
			Slug:          r.Slug,
			DisplayName:   r.DisplayName,
			Efforts:       r.Efforts,
			DefaultEffort: r.DefaultEffort,
		})
	}
	for _, p := range info.Presets {
		out.Presets = append(out.Presets, orchestratorPresetJSON{
			Slug:        p.Slug,
			DisplayName: p.DisplayName,
			ShortName:   p.ShortName,
		})
	}
	return out
}

func roleDefaultEffort(roles []orchestratorRoleModelJSON, slug, fallback string) string {
	for _, r := range roles {
		if r.Slug == slug && r.DefaultEffort != "" {
			return r.DefaultEffort
		}
	}
	return fallback
}

func buildAgentModelsSummary(spec daemon.AgentSpec, res *pb.ListModelsResponse, st *pb.DaemonSettings) agentModelsSummary {
	def := settingsDefaultsFor(st, spec.Kind)
	mOrch := buildOrchestratorSelectionJSON(def.Orchestrator)
	var mDef *machineDefaults
	if def.Model != "" || def.Effort != "" || def.Mode != pb.ApprovalMode_APPROVAL_MODE_UNSPECIFIED || mOrch != nil {
		mDef = &machineDefaults{
			Model:        def.Model,
			Effort:       def.Effort,
			Mode:         approvalModeFlag(def.Mode),
			Orchestrator: mOrch,
		}
	}
	effDefaultModel := def.Model
	if effDefaultModel == "" {
		effDefaultModel = res.DefaultModel
	}
	entries := make([]modelEntryJSON, 0, len(res.Models))
	for _, m := range res.Models {
		entries = append(entries, modelEntryJSON{
			Slug:            m.Slug,
			DisplayName:     m.DisplayName,
			Efforts:         m.Efforts,
			DefaultEffort:   m.DefaultEffort,
			ContextWindow:   m.ContextWindow,
			AutoUnavailable: m.AutoUnavailable,
			Orchestrator:    buildOrchestratorInfoJSON(m.Orchestrator),
		})
	}
	return agentModelsSummary{
		Agent:           spec.ID,
		Name:            spec.Name,
		DefaultModel:    effDefaultModel,
		MachineDefaults: mDef,
		Models:          entries,
	}
}

func settingsDefaultsFor(st *pb.DaemonSettings, kind pb.Agent) *pb.AgentDefaults {
	if st == nil {
		return &pb.AgentDefaults{}
	}
	switch kind {
	case pb.Agent_AGENT_CLAUDE:
		if st.Claude != nil {
			return st.Claude
		}
	case pb.Agent_AGENT_ANTIGRAVITY:
		if st.Antigravity != nil {
			return st.Antigravity
		}
	default:
		return &pb.AgentDefaults{Model: st.DefaultModel, Effort: st.DefaultEffort, Mode: st.DefaultMode}
	}
	return &pb.AgentDefaults{}
}

func approvalModeFlag(m pb.ApprovalMode) string {
	switch m {
	case pb.ApprovalMode_APPROVAL_MODE_ASK:
		return "ask"
	case pb.ApprovalMode_APPROVAL_MODE_AUTO:
		return "auto"
	case pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS:
		return "full"
	case pb.ApprovalMode_APPROVAL_MODE_PLAN:
		return "plan"
	default:
		return ""
	}
}

func allowedAgentNames() string {
	return strings.Join(daemon.AgentIDs(), " or ")
}

func formatDefaultsHeader(defModel, defEffort, defMode string) string {
	parts := []string{"model=" + defModel, "effort=" + defEffort, "mode=" + defMode}
	return "Defaults: " + strings.Join(parts, ", ") + "\n"
}

const (
	cliDefaultModelLabel = "CLI default"
	modelsTableHeader    = "MODEL\tNAME\tEFFORTS\n"
	orchRolesTableHeader = "  ROLE\tMODEL\tNAME\tEFFORTS\n"
)

func formatRolePair(model, effort string) string {
	if model == "" {
		return "-"
	}
	if effort != "" {
		return model + ":" + effort
	}
	return model
}

func activeMachineOrchestrator(mDef *machineDefaults, m modelEntryJSON) *orchestratorSelectionJSON {
	if mDef == nil || mDef.Orchestrator == nil || mDef.Model == "" {
		return nil
	}
	defModel := strings.TrimSpace(mDef.Model)
	if defModel == m.Slug ||
		(m.DisplayName != "" && strings.EqualFold(defModel, m.DisplayName)) ||
		strings.HasPrefix(defModel, "gemini-pro-orchestrator") ||
		strings.EqualFold(defModel, "orchestrator") ||
		strings.HasPrefix(strings.ToLower(defModel), "orchestrator (") {
		return mDef.Orchestrator
	}
	if m.Orchestrator != nil {
		for _, p := range m.Orchestrator.Presets {
			if defModel == p.Slug || (p.DisplayName != "" && strings.EqualFold(defModel, p.DisplayName)) {
				return mDef.Orchestrator
			}
		}
	}
	return nil
}

func resolveRoleDefault(cliModel, cliEff, mModel, mEff string, roles []orchestratorRoleModelJSON) (model, effort, source string) {
	model, effort, source = cliModel, cliEff, "(CLI)"
	if mModel == "" && mEff == "" {
		return model, effort, source
	}
	source = "(machine)"
	if mModel != "" {
		model = mModel
		if mEff != "" {
			effort = mEff
		} else {
			effort = roleDefaultEffort(roles, mModel, effort)
		}
	} else {
		effort = mEff
	}
	return model, effort, source
}

func cleanTerminal(s string) string { return terminalText(s, false) }

func writeOrchestratorDetails(out io.Writer, info *orchestratorInfoJSON, mOrch *orchestratorSelectionJSON) error {
	if info == nil {
		return nil
	}
	switch info.Mode {
	case "dual_role":
		var mpModel, mpEff, meModel, meEff string
		if mOrch != nil {
			mpModel, mpEff = mOrch.PlannerModel, mOrch.PlannerEffort
			meModel, meEff = mOrch.ExecutorModel, mOrch.ExecutorEffort
		}
		pModel, pEff, pSrc := resolveRoleDefault(info.DefaultPlannerModel, info.DefaultPlannerEffort, mpModel, mpEff, info.Planners)
		eModel, eEff, eSrc := resolveRoleDefault(info.DefaultExecutorModel, info.DefaultExecutorEffort, meModel, meEff, info.Executors)
		headerParts := []string{
			"planner=" + cleanTerminal(formatRolePair(pModel, pEff)) + " " + pSrc,
			"executor=" + cleanTerminal(formatRolePair(eModel, eEff)) + " " + eSrc,
		}
		io.WriteString(out, "\nOrchestrator (dual-role):\n  Defaults: "+strings.Join(headerParts, ", ")+"\n")
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		io.WriteString(w, orchRolesTableHeader)
		writeRoles := func(role string, roles []orchestratorRoleModelJSON, defModel, defEff string) {
			for _, r := range roles {
				eff := "-"
				if len(r.Efforts) > 0 {
					eff = strings.Join(r.Efforts, ",")
				}
				marker := ""
				if r.Slug == defModel {
					if defEff != "" {
						marker = " (default: " + defEff + ")"
					} else {
						marker = " (default)"
					}
				}
				display := r.DisplayName
				if display == "" {
					display = "-"
				}
				io.WriteString(w, "  "+role+"\t"+cleanTerminal(r.Slug)+"\t"+cleanTerminal(display)+"\t"+cleanTerminal(eff)+marker+"\n")
			}
		}
		writeRoles("planner", info.Planners, pModel, pEff)
		writeRoles("executor", info.Executors, eModel, eEff)
		return w.Flush()

	case "legacy_presets":
		presets := make([]string, 0, len(info.Presets))
		for _, p := range info.Presets {
			s := cleanTerminal(p.Slug)
			if p.Slug == info.DefaultPresetSlug {
				s += " (default)"
			}
			presets = append(presets, s)
		}
		line := "\nOrchestrator (legacy presets)"
		if len(presets) > 0 {
			line += ": " + strings.Join(presets, ", ")
		}
		io.WriteString(out, line+"\n")

	case "fixed":
		p := info.FixedPlannerLabel
		if p == "" {
			p = formatRolePair(info.DefaultPlannerModel, info.DefaultPlannerEffort)
		}
		e := info.FixedExecutorLabel
		if e == "" {
			e = formatRolePair(info.DefaultExecutorModel, info.DefaultExecutorEffort)
		}
		io.WriteString(out, "\nOrchestrator (fixed): "+cleanTerminal(p)+" / "+cleanTerminal(e)+"\n")
	}
	return nil
}

func writeModelsTables(out io.Writer, summaries []agentModelsSummary) error {
	for idx, sum := range summaries {
		if idx > 0 {
			io.WriteString(out, "\n")
		}
		defModel := sum.DefaultModel
		if defModel == "" {
			defModel = cliDefaultModelLabel
		} else if sum.MachineDefaults != nil && sum.MachineDefaults.Model != "" {
			defModel += " (machine)"
		} else {
			defModel += " (CLI)"
		}
		defEffort := "model default"
		if sum.MachineDefaults != nil && sum.MachineDefaults.Effort != "" {
			defEffort = sum.MachineDefaults.Effort + " (machine)"
		}
		defMode := "follow CLI settings"
		if sum.MachineDefaults != nil && sum.MachineDefaults.Mode != "" {
			defMode = sum.MachineDefaults.Mode + " (machine)"
		}
		io.WriteString(out, "Agent: "+sum.Agent+" ("+sum.Name+")\n")
		io.WriteString(out, formatDefaultsHeader(terminalText(defModel, false), terminalText(defEffort, false), defMode))
		w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
		io.WriteString(w, modelsTableHeader)
		for _, m := range sum.Models {
			eff := "-"
			if len(m.Efforts) > 0 {
				eff = strings.Join(m.Efforts, ",")
			}
			marker := ""
			if m.Slug == sum.DefaultModel {
				marker = " (default)"
			}
			display := m.DisplayName
			if display == "" {
				display = "-"
			}
			io.WriteString(w, terminalText(m.Slug, false)+"\t"+terminalText(display, false)+"\t"+terminalText(eff, false)+marker+"\n")
		}
		if err := w.Flush(); err != nil {
			return err
		}
		for _, m := range sum.Models {
			if m.Orchestrator != nil {
				if err := writeOrchestratorDetails(out, m.Orchestrator, activeMachineOrchestrator(sum.MachineDefaults, m)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

var modeNames = map[string]pb.ApprovalMode{
	"ask": pb.ApprovalMode_APPROVAL_MODE_ASK, "auto": pb.ApprovalMode_APPROVAL_MODE_AUTO,
	"full": pb.ApprovalMode_APPROVAL_MODE_FULL_ACCESS, "plan": pb.ApprovalMode_APPROVAL_MODE_PLAN,
}

func runMode(args []string) error {
	if err := needArgs(args, 2, "session mode ID ask|auto|full|plan"); err != nil {
		return err
	}
	mode, ok := modeNames[args[1]]
	if !ok {
		return fmt.Errorf("mode must be ask, auto, full or plan")
	}
	_, err := dial().SetApprovalMode(context.Background(), connect.NewRequest(&pb.SetApprovalModeRequest{SessionId: args[0], Mode: mode}))
	return explain(err)
}

func runRename(args []string) error {
	if err := needArgs(args, 1, "session rename ID [TITLE]"); err != nil {
		return err
	}
	_, err := dial().RenameSession(context.Background(), connect.NewRequest(&pb.RenameSessionRequest{SessionId: args[0], Title: strings.Join(args[1:], " ")}))
	return explain(err)
}

func runCompact(args []string) error {
	if err := needArgs(args, 1, "session compact ID"); err != nil {
		return err
	}
	_, err := dial().Compact(context.Background(), connect.NewRequest(&pb.CompactRequest{SessionId: args[0]}))
	return explain(err)
}

var planChoices = map[string]pb.PlanChoice{
	"implement": pb.PlanChoice_PLAN_CHOICE_IMPLEMENT, "clear": pb.PlanChoice_PLAN_CHOICE_CLEAR_AND_IMPLEMENT,
	"keep": pb.PlanChoice_PLAN_CHOICE_KEEP_PLANNING,
}

func runPlan(args []string) error {
	if err := needArgs(args, 2, "session plan ID implement|clear|keep"); err != nil {
		return err
	}
	choice, ok := planChoices[args[1]]
	if !ok {
		return fmt.Errorf("answer must be implement, clear or keep")
	}
	_, err := dial().AnswerPlan(context.Background(), connect.NewRequest(&pb.AnswerPlanRequest{SessionId: args[0], Choice: choice}))
	return explain(err)
}

func runFork(args []string) error {
	if err := needArgs(args, 1, "session fork ID"); err != nil {
		return err
	}
	res, err := dial().ForkSession(context.Background(), connect.NewRequest(&pb.ForkSessionRequest{SessionId: args[0]}))
	if err != nil {
		return explain(err)
	}
	id := res.Msg.Session.Id
	os.Stdout.WriteString("forked into " + id + "; attach with `remote-agent session attach " + id[:8] + "`\n")
	return nil
}

func runResume(args []string) error {
	if err := needArgs(args, 1, "session resume ID"); err != nil {
		return err
	}
	res, err := dial().ResumeSession(context.Background(), connect.NewRequest(&pb.ResumeSessionRequest{SessionId: args[0]}))
	if err != nil {
		return explain(err)
	}
	id := res.Msg.Session.Id
	os.Stdout.WriteString("resumed " + id + "; attach with `remote-agent session attach " + id[:8] + "`\n")
	return nil
}
