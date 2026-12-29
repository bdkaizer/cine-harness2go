package atif

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// ConsolidateOptions configures [Consolidate].
type ConsolidateOptions struct {
	// CreateTime is written into the output meta header (RFC 3339); empty omits it.
	CreateTime string
}

type turnState int

const (
	stateIdle turnState = iota
	stateGenerating
	stateObserved
)

// trajBuilder folds one trajectory's linear event stream (RFC 0004 Phase 2).
type trajBuilder struct {
	id, sessionID string
	base          Trajectory
	steps         []*Step
	cur           *Step
	state         turnState
	actions       map[string]*Action
	actionStep    map[string]*Step
	byResponse    map[string]*Step
	stepResponse  map[*Step]string
	firstEventTS  string
	lastEventTS   string
}

func newTrajBuilder(id, sessionID string) *trajBuilder {
	return &trajBuilder{
		id: id, sessionID: sessionID,
		actions: map[string]*Action{}, actionStep: map[string]*Step{},
		byResponse: map[string]*Step{}, stepResponse: map[*Step]string{},
	}
}

// Consolidate folds a linear "events" document into a "trajectories"
// document per RFC 0004 (Phase 2 turn state machine and Phase 3 derived
// fields). Events carrying `branch` yield [ErrBranchUnsupported]. Every
// trajectory must have received `agent.name` through a `{ trajectory }`
// patch. Extension rows pass through after all trajectories.
func Consolidate(doc *Document, opts ConsolidateOptions) (DocumentMeta, []Record, error) {
	if doc == nil || doc.Meta.DocumentType != DocEvents {
		return DocumentMeta{}, nil, fmt.Errorf("%w: consolidate requires an events document", ErrInvalidRecord)
	}
	var order []string
	builders := map[string]*trajBuilder{}
	sessions := map[string]*Session{}
	var sessionOrder []string
	var exts []Record
	seen := map[string]struct{}{}
	for _, rec := range doc.Records {
		switch rec.Type {
		case TypeExtension:
			exts = append(exts, rec)
			continue
		case TypeEvent:
		default:
			return DocumentMeta{}, nil, fmt.Errorf("%w: %s row in events document", ErrInvalidRecord, rec.Type)
		}
		if err := ValidateEvent(rec); err != nil {
			return DocumentMeta{}, nil, err
		}
		key := eventKey(rec)
		if _, dup := seen[key]; dup {
			continue // RFC Phase 1: deduplicate repeated event IDs
		}
		seen[key] = struct{}{}
		ev := rec.Event
		if ev.Session != nil {
			s, ok := sessions[rec.SessionID]
			if !ok {
				s = &Session{}
				sessions[rec.SessionID] = s
				sessionOrder = append(sessionOrder, rec.SessionID)
			}
			mergeSession(s, ev.Session)
			continue
		}
		b, ok := builders[rec.TrajectoryID]
		if !ok {
			b = newTrajBuilder(rec.TrajectoryID, rec.SessionID)
			builders[rec.TrajectoryID] = b
			order = append(order, rec.TrajectoryID)
		}
		if b.sessionID == "" {
			b.sessionID = rec.SessionID
		}
		b.fold(ev)
	}

	var out []Record
	trajRecs := make([]Record, 0, len(order))
	var stepRecs [][]Record
	sessionBounds := map[string][2]time.Time{}
	for _, id := range order {
		b := builders[id]
		t, steps, err := b.finish()
		if err != nil {
			return DocumentMeta{}, nil, err
		}
		trajRecs = append(trajRecs, Record{Type: TypeTrajectory, SessionID: b.sessionID, TrajectoryID: id, Trajectory: t})
		var srs []Record
		for _, s := range steps {
			srs = append(srs, Record{Type: TypeStep, SessionID: b.sessionID, TrajectoryID: id, Step: s})
		}
		stepRecs = append(stepRecs, srs)
		if b.sessionID != "" {
			bounds := sessionBounds[b.sessionID]
			if st, ok := parseTS(t.StartTime); ok && (bounds[0].IsZero() || st.Before(bounds[0])) {
				bounds[0] = st
			}
			if et, ok := parseTS(t.EndTime); ok && et.After(bounds[1]) {
				bounds[1] = et
			}
			sessionBounds[b.sessionID] = bounds
		}
	}
	for _, sid := range sessionOrder {
		s := *sessions[sid]
		if b, ok := sessionBounds[sid]; ok {
			if !b[0].IsZero() {
				s.StartTime = b[0].UTC().Format(time.RFC3339Nano)
			}
			if !b[1].IsZero() {
				s.EndTime = b[1].UTC().Format(time.RFC3339Nano)
			}
		}
		out = append(out, Record{Type: TypeSession, SessionID: sid, Session: &s})
	}
	for i := range trajRecs {
		out = append(out, trajRecs[i])
		out = append(out, stepRecs[i]...)
	}
	out = append(out, exts...)
	meta := DocumentMeta{SchemaVersion: SchemaVersion, DocumentType: DocTrajectories, CreateTime: opts.CreateTime}
	return meta, out, nil
}

func parseTS(s string) (time.Time, bool) {
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil
}

// later returns whichever RFC 3339 timestamp is later (b wins ties/invalid a).
func later(a, b string) string {
	if b == "" {
		return a
	}
	ta, okA := parseTS(a)
	tb, okB := parseTS(b)
	if !okA || (okB && tb.After(ta)) {
		return b
	}
	return a
}

func (b *trajBuilder) touch(ts string) {
	if b.firstEventTS == "" {
		b.firstEventTS = ts
	}
	b.lastEventTS = later(b.lastEventTS, ts)
}

func (b *trajBuilder) fold(ev *Event) {
	b.touch(ev.Timestamp)
	switch {
	case ev.Trajectory != nil:
		mergeTrajectory(&b.base, ev.Trajectory)
	case ev.Step != nil:
		b.foldStep(ev)
	case ev.Action != nil:
		b.foldAction(ev)
	}
}

func isMetricsOnly(s *Step) bool {
	return len(s.Content) == 0 && len(s.Actions) == 0 && s.Error == nil && len(s.Extensions) == 0 &&
		s.Model == nil && (s.Metrics != nil || s.StopReason != "")
}

func (b *trajBuilder) foldStep(ev *Event) {
	in := ev.Step
	if in.Source != SourceAgent { // R3/R4
		b.cur = nil
		s := &Step{Source: in.Source}
		b.steps = append(b.steps, s)
		b.mergeIntoStep(s, ev)
		b.state = stateIdle
		return
	}
	if ev.ResponseID != "" { // R5
		if s, ok := b.byResponse[ev.ResponseID]; ok {
			b.mergeIntoStep(s, ev)
			return
		}
	}
	if isMetricsOnly(in) { // R9
		target := b.cur
		if target == nil {
			for i := len(b.steps) - 1; i >= 0; i-- {
				if b.steps[i].Source == SourceAgent {
					target = b.steps[i]
					break
				}
			}
		}
		if target != nil {
			b.mergeIntoStep(target, ev)
		}
		return
	}
	if b.canCoalesce(ev.ResponseID) { // R7
		b.mergeIntoStep(b.cur, ev)
		return
	}
	b.openAgentStep(ev) // R6/R8/R10
}

func (b *trajBuilder) canCoalesce(responseID string) bool {
	if b.state != stateGenerating || b.cur == nil {
		return false
	}
	curResp := b.stepResponse[b.cur]
	return (responseID != "" && responseID == curResp) || (responseID == "" && b.cur.StopReason == "")
}

func (b *trajBuilder) openAgentStep(ev *Event) {
	s := &Step{Source: SourceAgent}
	b.steps = append(b.steps, s)
	b.cur = s
	b.state = stateGenerating
	b.mergeIntoStep(s, ev)
}

func (b *trajBuilder) foldAction(ev *Event) {
	in := ev.Action
	if a, ok := b.actions[in.ActionID]; ok { // R2
		mergeAction(a, in)
		a.EventIDs = append(a.EventIDs, ev.EventID)
		owner := b.actionStep[in.ActionID]
		owner.EndTime = later(owner.EndTime, later(ev.Timestamp, a.EndTime))
		if owner == b.cur {
			b.state = stateObserved
		}
		return
	}
	// New standalone action declaration: wrap as an agent step slice.
	wrapped := &Event{EventID: ev.EventID, Timestamp: ev.Timestamp, ResponseID: ev.ResponseID,
		Step: &Step{Source: SourceAgent, Actions: []*Action{cloneAction(in)}}}
	if ev.ResponseID != "" {
		if s, ok := b.byResponse[ev.ResponseID]; ok { // R5
			b.mergeIntoStep(s, wrapped)
			return
		}
	}
	if b.canCoalesce(ev.ResponseID) { // R7
		b.mergeIntoStep(b.cur, wrapped)
		return
	}
	b.openAgentStep(wrapped)
}

func cloneAction(a *Action) *Action {
	c := *a
	c.EventIDs = nil
	c.Output = slices.Clone(a.Output)
	return &c
}

func (b *trajBuilder) mergeIntoStep(s *Step, ev *Event) {
	in := ev.Step
	s.EventIDs = append(s.EventIDs, ev.EventID)
	if s.StartTime == "" {
		s.StartTime = in.StartTime
		if s.StartTime == "" {
			s.StartTime = ev.Timestamp
		}
	}
	s.EndTime = later(later(s.EndTime, ev.Timestamp), in.EndTime)
	setStr(&s.AgentName, in.AgentName)
	if in.Model != nil {
		if s.Model == nil {
			s.Model = &ModelMetadata{}
		}
		mergeModel(s.Model, in.Model)
	}
	for _, p := range in.Content {
		s.Content = appendPart(s.Content, p)
	}
	for _, a := range in.Actions {
		if existing, ok := b.actions[a.ActionID]; ok {
			mergeAction(existing, a)
			existing.EventIDs = append(existing.EventIDs, ev.EventID)
			continue
		}
		na := cloneAction(a)
		na.EventIDs = []string{ev.EventID}
		if na.Error != nil {
			na.Errored = ptr(true)
		}
		s.Actions = append(s.Actions, na)
		b.actions[a.ActionID] = na
		b.actionStep[a.ActionID] = s
		if !hasActionPart(s.Content, a.ActionID) {
			s.Content = append(s.Content, ContentPart{ActionID: a.ActionID})
		}
		s.EndTime = later(s.EndTime, na.EndTime)
	}
	if in.Error != nil {
		s.Error = mergeError(s.Error, in.Error)
	}
	setStr(&s.StopReason, in.StopReason)
	if in.Metrics != nil {
		if s.Metrics == nil {
			s.Metrics = &StepMetrics{}
		}
		mergeMetrics(s.Metrics, in.Metrics)
	}
	if ev.ResponseID != "" {
		if _, ok := b.stepResponse[s]; !ok {
			b.stepResponse[s] = ev.ResponseID
		}
		b.byResponse[ev.ResponseID] = s
		if s.Metrics != nil && s.Metrics.ResponseID == "" {
			s.Metrics.ResponseID = ev.ResponseID
		}
	}
	s.Extensions = mergeExtensions(s.Extensions, in.Extensions)
}

func hasActionPart(parts []ContentPart, id string) bool {
	for _, p := range parts {
		if p.ActionID == id {
			return true
		}
	}
	return false
}

func foldEligible(p ContentPart) bool { return len(p.Extensions) == 0 }

// appendPart appends p, folding adjacent text and unsigned reasoning parts.
func appendPart(parts []ContentPart, p ContentPart) []ContentPart {
	p.Type = ""
	if n := len(parts); n > 0 && foldEligible(parts[n-1]) && foldEligible(p) {
		prev := &parts[n-1]
		switch {
		case prev.Text != nil && p.Text != nil:
			joined := *prev.Text + *p.Text
			prev.Text = &joined
			return parts
		case prev.Reasoning != nil && p.Reasoning != nil &&
			prev.Reasoning.Text != nil && p.Reasoning.Text != nil &&
			prev.Reasoning.Signature == "" && p.Reasoning.Signature == "" &&
			deref(prev.Reasoning.Summarized) == deref(p.Reasoning.Summarized):
			joined := *prev.Reasoning.Text + *p.Reasoning.Text
			r := *prev.Reasoning
			r.Text = &joined
			prev.Reasoning = &r
			return parts
		}
	}
	return append(parts, p)
}

func deref(b *bool) bool { return b != nil && *b }

func ptr[T any](v T) *T { return &v }

// finish applies Phase 3 derived fields.
func (b *trajBuilder) finish() (*Trajectory, []*Step, error) {
	t := b.base
	if t.Agent == nil || t.Agent.Name == "" {
		return nil, nil, fmt.Errorf("%w: trajectory %s has no agent.name", ErrInvalidRecord, b.id)
	}
	steps := make([]*Step, len(b.steps))
	var start, end string
	for i, src := range b.steps {
		s := *src
		s.StepID = ptr(i + 1)
		s.Content = typedParts(s.Content)
		s.Actions = make([]*Action, len(src.Actions))
		for k, a := range src.Actions {
			ca := *a
			ca.Output = typedParts(a.Output)
			if ca.Canonical != nil {
				c := *ca.Canonical
				c.Type = canonicalType(&c)
				ca.Canonical = &c
			}
			s.Actions[k] = &ca
		}
		steps[i] = &s
		if start == "" {
			start = s.StartTime
		} else if st, ok := parseTS(s.StartTime); ok {
			if cur, ok2 := parseTS(start); ok2 && st.Before(cur) {
				start = s.StartTime
			}
		}
		end = later(end, s.EndTime)
	}
	if len(steps) == 0 {
		start, end = b.firstEventTS, b.lastEventTS
	}
	t.StartTime, t.EndTime = start, end
	if n := len(steps); n > 0 {
		t.StepCount, t.FirstStepID = ptr(n), ptr(1)
	} else {
		t.StepCount = ptr(0)
	}
	if t.Status == "" {
		t.Status = deriveStatus(steps)
	}
	if t.AncestorTrajectoryIDs == nil && t.ParentTrajectoryID == "" {
		t.AncestorTrajectoryIDs = []string{}
		t.TrajectoryDepth = ptr(0)
	}
	if t.FinalMetrics == nil {
		t.FinalMetrics = rollup(steps, start, end)
	}
	return &t, steps, nil
}

func typedParts(in []ContentPart) []ContentPart {
	out := make([]ContentPart, len(in))
	for i, p := range in {
		switch {
		case p.Text != nil:
			p.Type = "text"
		case p.Reasoning != nil:
			p.Type = "reasoning"
		case len(p.Data) > 0:
			p.Type = "data"
		case p.ActionID != "":
			p.Type = "action"
		}
		out[i] = p
	}
	return out
}

func canonicalType(c *CanonicalAction) string {
	switch {
	case c.ShellCommand != nil:
		return "shell_command"
	case c.Subagent != nil:
		return "subagent"
	case c.MessageSend != nil:
		return "message_send"
	case c.MessageRead != nil:
		return "message_read"
	case c.Extension != nil:
		return "extension"
	}
	return c.Type
}

func deriveStatus(steps []*Step) string {
	if len(steps) == 0 {
		return "running"
	}
	last := steps[len(steps)-1]
	if last.Source != SourceAgent {
		return "running"
	}
	switch last.StopReason {
	case "completed":
		return "completed"
	case "cancelled":
		return "cancelled"
	case "context_limit":
		return "context_limit"
	case "max_tokens", "errored", "timed_out", "refused":
		return "failed"
	}
	return "running"
}

func addI(dst **int64, v *int64) {
	if v == nil {
		return
	}
	if *dst == nil {
		*dst = ptr(int64(0))
	}
	**dst += *v
}

// rollup derives FinalMetrics: token sums over present fields only,
// total_llm_calls counting metric-bearing steps and actions, all-or-nothing
// total_cost_usd with a uniform cost_source, and wall-clock duration.
func rollup(steps []*Step, start, end string) *FinalMetrics {
	fm := &FinalMetrics{TotalSteps: ptr(len(steps))}
	calls := 0
	costOK, cost := true, 0.0
	source, uniform := "", true
	add := func(m *StepMetrics) {
		if m == nil {
			return
		}
		calls++
		addI(&fm.TotalInputTokens, m.InputTokens)
		addI(&fm.TotalOutputTokens, m.OutputTokens)
		addI(&fm.TotalCacheReadTokens, m.CacheReadTokens)
		addI(&fm.TotalCacheWriteTokens, m.CacheWriteTokens)
		addI(&fm.TotalReasoningTokens, m.ReasoningTokens)
		if m.CostUSD == nil {
			costOK = false
		} else {
			cost += *m.CostUSD
		}
		switch {
		case m.CostSource == "":
		case source == "":
			source = m.CostSource
		case source != m.CostSource:
			uniform = false
		}
	}
	for _, s := range steps {
		add(s.Metrics)
		for _, a := range s.Actions {
			add(a.Metrics)
		}
	}
	fm.TotalLLMCalls = ptr(calls)
	if calls > 0 && costOK {
		// Round to 1e-12 USD to avoid float noise in summed costs.
		fm.TotalCostUSD = ptr(math.Round(cost*1e12) / 1e12)
		if uniform && source != "" {
			fm.CostSource = source
		}
	}
	if st, ok := parseTS(start); ok {
		if et, ok2 := parseTS(end); ok2 && !et.Before(st) {
			fm.TotalDurationMS = ptr(float64(et.Sub(st).Microseconds()) / 1000)
		}
	}
	return fm
}
