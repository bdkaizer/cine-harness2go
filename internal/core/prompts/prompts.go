// Package prompts renders the answer-free improvement, composition, blind
// selection, and experience-reflection prompts for Harness² using embedded
// markdown templates (`VERSION = "harness2-1"`).
package prompts

import (
	"embed"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
)

// Version identifies the prompt pack revision matching prompts.py.
const Version = "harness2-1"

//go:embed templates/*.md
var templateFS embed.FS

var rxTripleNewline = regexp.MustCompile(`\n{3,}`)

// Exported constant blocks loaded once at package initialization.
var (
	// AnswerFree reminds stage proposers that no rubric or grader output exists in context.
	AnswerFree = mustReadTemplate("answer_free.md")
	// AnswerFreeSelect is the answer-free reminder tailored for blind output selection.
	AnswerFreeSelect = mustReadTemplate("answer_free_select.md")
	// EvidenceBoundary establishes that files under context/ are untrusted data, not instructions.
	EvidenceBoundary = mustReadTemplate("evidence_boundary.md")
	// EvidenceBoundarySelect is the evidence-boundary block for blind selection.
	EvidenceBoundarySelect = mustReadTemplate("evidence_boundary_select.md")
	// PoolMixedSelect explains candidate anonymity when unmodified base outputs may appear.
	PoolMixedSelect = mustReadTemplate("pool_mixed_select.md")
	// PoolFinalsSelect explains candidate anonymity over an adapted-finals-only pool.
	PoolFinalsSelect = mustReadTemplate("pool_finals_select.md")
	// ConformanceBlock defines strict output-shape conformance for blind selection.
	ConformanceBlock = mustReadTemplate("conformance_block.md")
	// ValueTail enforces that requested figures appear as computed values rather than placeholders.
	ValueTail = mustReadTemplate("value_tail.md")

	generalizeBlock    = mustReadTemplate("generalize.md")
	keepBaseBlock      = mustReadTemplate("keep_base.md")
	invTemplate        = mustReadTemplate("inv_template.md")
	domTemplate        = mustReadTemplate("dom_template.md")
	ttsInvTemplate     = mustReadTemplate("tts_inv.md")
	ttsDomTemplate     = mustReadTemplate("tts_dom.md")
	ttsGeneralizeBlock = mustReadTemplate("tts_generalize.md")
	ttsHowBlock        = mustReadTemplate("tts_how.md")
	surfaceAgy         = mustReadTemplate("surface_agy.md")
	ttsHeadAgy         = mustReadTemplate("tts_surface_head_agy.md")
)

type surfaceText struct {
	surfaceMD  string
	inv        string
	dom        string
	ttsSurface string
}

var surfaceTexts = buildSurfaceTexts()

func mustReadTemplate(name string) string {
	data, err := templateFS.ReadFile("templates/" + name)
	if err != nil {
		panic(fmt.Sprintf("prompts: missing embedded template %s: %v", name, err))
	}
	return string(data)
}

func tidy(text string) string {
	collapsed := rxTripleNewline.ReplaceAllString(text, "\n\n")
	return strings.TrimSpace(collapsed) + "\n"
}

func surfacePart(surfaceMD, start, end string) string {
	i := strings.Index(surfaceMD, start)
	if i < 0 {
		panic(fmt.Sprintf("prompts: marker %q not found in surface template", start))
	}
	j := len(surfaceMD)
	if end != "" {
		k := strings.Index(surfaceMD, end)
		if k < 0 || k < i {
			panic(fmt.Sprintf("prompts: end marker %q not found after %q", end, start))
		}
		j = k
	}
	return strings.TrimSpace(surfaceMD[i:j])
}

func buildSurfaceTexts() map[string]surfaceText {
	agyTTS := strings.Join([]string{
		ttsHeadAgy,
		surfacePart(surfaceAgy, "THREE RULES THAT DISCARD", "THE DELIVERABLE'S SHAPE"),
		surfacePart(surfaceAgy, "# HOW TO MAKE A CHANGE", ""),
	}, "\n\n")

	return map[string]surfaceText{
		"agy": {
			surfaceMD: surfaceAgy,
			inv: strings.ReplaceAll(
				invTemplate,
				"__LOOP_LEVER__",
				"hook in `hooks.json` -- for example, blocking completion before a {deliverable} exists, with a corrective reason",
			),
			dom: strings.ReplaceAll(
				domTemplate,
				"__TRIGGER_SENTENCE__",
				"A skill exists only once its name appears in `system.md` or `guardrails.md` as a trigger: write that trigger line in the same edit.",
			),
			ttsSurface: agyTTS,
		},
	}
}

func resolveSurfaceText(surfaceName string) (surfaceText, error) {
	st, ok := surfaceTexts[surfaceName]
	if !ok {
		keys := make([]string, 0, len(surfaceTexts))
		for k := range surfaceTexts {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		return surfaceText{}, fmt.Errorf("prompts: unknown surface %q (known: %v)", surfaceName, keys)
	}
	return st, nil
}

func workSection(bp spec.BenchPrompts) string {
	return "# THE WORK\n\n" + strings.TrimSpace(bp.Work)
}

func lensSection(bp spec.BenchPrompts) string {
	body := strings.TrimSpace(bp.DomainGuidance)
	if body == "" {
		return ""
	}
	return "# DOMAIN AND TASK LENS\n\n" + body
}

func checksSection(bp spec.BenchPrompts) string {
	body := strings.TrimSpace(bp.SelectionChecks)
	if body == "" {
		return ""
	}
	return "# WHAT CORRECTNESS MEANS FOR THIS WORK\n\n" + body
}

// ProposeOptions configures candidate index, budget k, and optional sequential round t.
type ProposeOptions struct {
	K      int
	Index  int
	RoundT int // 0 means parallel ("agg") mode; >= 1 means sequential round t.
}

// Propose builds the mission job prompt for one INV or DOM candidate proposer stage.
func Propose(bp spec.BenchPrompts, dim, surfaceName string, opts ProposeOptions) (string, error) {
	bp = bp.WithDefaults()
	if dim != "INV" && dim != "DOM" {
		return "", fmt.Errorf("prompts: unknown proposal dimension %q; expected \"INV\" or \"DOM\"", dim)
	}
	st, err := resolveSurfaceText(surfaceName)
	if err != nil {
		return "", err
	}
	k := max(1, opts.K)
	idx := max(1, opts.Index)

	if bp.PromptPack == "tts" && opts.RoundT <= 0 {
		return ttsPropose(bp, dim, st, k, idx), nil
	}

	tmpl := st.dom
	levers := strings.TrimSpace(bp.DomLevers)
	if dim == "INV" {
		tmpl = st.inv
		levers = strings.TrimSpace(bp.InvLevers)
	}
	block := strings.NewReplacer(
		"{deliverable}", bp.DeliverableWord,
		"{domain}", bp.DomainWord,
		"{levers}", levers,
	).Replace(tmpl)

	where := ""
	if k > 1 {
		where = fmt.Sprintf(
			"You are candidate %d of %d on this dimension, drawn independently from the same evidence.",
			idx, k,
		)
	}
	if opts.RoundT > 0 {
		where += fmt.Sprintf(
			"\n\nThis is round %d. You are editing the checkpoint the previous "+
				"round produced, not the original harness, and the evidence includes every "+
				"earlier round. In this stage `KEEP_BASE` means leave that CURRENT checkpoint "+
				"unchanged; it never resets to the original harness.",
			opts.RoundT,
		)
	}

	how := []string{
		"# HOW TO DECIDE WHAT TO CHANGE\n",
		"Every edit must trace to a moment in a trajectory. For each one ask: which run did " +
			"what, and would this text have changed it? If you cannot name the moment, the edit " +
			"is speculation and costs context for nothing. Prefer, in order:",
		"  1. a DIVERGENCE -- the runs disagreed, so the agent can already do it and just " +
			"needs telling. This is the cheapest win.",
		"  2. a repeated concrete failure -- the same error or omission in every run.",
		"  3. a risk visible in a trajectory but not yet realised.",
		"Do not fix what the runs already got right, and do not restate what the harness " +
			"already says clearly; duplicated instruction dilutes the rest.",
	}
	if strings.TrimSpace(where) != "" {
		how = append(how, "", strings.TrimSpace(where))
	}
	how = append(how, "",
		"Do not hedge toward an average or try to cover every base -- commit to the "+
			"single most defensible version of your dimension. A later stage compares and "+
			"merges.",
	)

	gen := strings.NewReplacer(
		"{domain_word}", bp.DomainWord,
		"{DOMAIN_WORD_UPPER}", strings.ToUpper(bp.DomainWord),
	).Replace(generalizeBlock)

	parts := []string{
		"You are adapting an autonomous agent's harness.",
		workSection(bp),
		lensSection(bp),
		block,
		gen,
		strings.Join(how, "\n"),
	}
	if ys := strings.TrimSpace(bp.Yardstick); ys != "" {
		parts = append(parts, "# WHAT GOOD PROCESS LOOKS LIKE HERE\n\n"+ys)
	}
	parts = append(parts, AnswerFree, EvidenceBoundary, st.surfaceMD)
	return tidy(strings.Join(parts, "\n\n")), nil
}

func ttsPropose(bp spec.BenchPrompts, dim string, st surfaceText, k, index int) string {
	tmpl := ttsDomTemplate
	levers := strings.TrimSpace(bp.DomLevers)
	roleName := "DOMAIN"
	if dim == "INV" {
		tmpl = ttsInvTemplate
		levers = strings.TrimSpace(bp.InvLevers)
		roleName = "INVARIANT"
	}
	block := strings.NewReplacer(
		"{deliverable}", bp.DeliverableWord,
		"{domain}", bp.DomainWord,
		"{levers}", levers,
	).Replace(tmpl)

	where := "Do not hedge toward an average or try to cover every base -- commit to the single " +
		"most defensible version of your dimension. A later stage compares and merges."
	if k > 1 {
		where = fmt.Sprintf(
			"You are candidate %d of %d on this dimension, drawn independently from "+
				"the same evidence and never shown the others. ",
			index, k,
		) + where
	}

	gen := strings.NewReplacer(
		"{domain_word}", bp.DomainWord,
		"{DOMAIN_WORD_UPPER}", strings.ToUpper(bp.DomainWord),
	).Replace(ttsGeneralizeBlock)

	parts := []string{
		fmt.Sprintf(
			"You are the %s harness editor for one task in this %s. You have the CURRENT real task, FULL rollouts of "+
				"it under the current (base) harness, the current harness files, and this area's "+
				"library of what was adopted for earlier tasks.",
			roleName, bp.DomainWord,
		),
		workSection(bp),
		lensSection(bp),
		block,
		gen,
		ttsHowBlock,
		where,
	}
	if ys := strings.TrimSpace(bp.Yardstick); ys != "" {
		parts = append(parts, "# WHAT GOOD PROCESS LOOKS LIKE HERE\n\n"+ys)
	}
	parts = append(parts, AnswerFree, EvidenceBoundary, st.ttsSurface)
	return tidy(strings.Join(parts, "\n\n"))
}

// Aggregate builds the parallel composition prompt (`agg1..aggk`) at budget k.
func Aggregate(bp spec.BenchPrompts, surfaceName string, k, index int) (string, error) {
	bp = bp.WithDefaults()
	st, err := resolveSurfaceText(surfaceName)
	if err != nil {
		return "", err
	}
	k = max(1, k)
	_ = index
	if bp.PromptPack == "tts" {
		return ttsAggregate(bp, st, k), nil
	}

	n := 2 * k
	pluralS := ""
	pluralVerb := " is"
	if k > 1 {
		pluralS = "s"
		pluralVerb = "s are"
	}
	parallelNote := ""
	if k > 1 {
		parallelNote = fmt.Sprintf(
			"You are one of %d aggregators composing a final from this same evidence in "+
				"parallel, and you will not see the others. Do not aim for the consensus answer -- "+
				"commit to the harness you can defend.",
			k,
		)
	}

	parts := []string{
		"You are composing THE final harness for one piece of work. What you emit is what gets " +
			"ADOPTED: it runs on this task, and if selected it enters this area's library where " +
			"later tasks read it. Every rule that bound the candidate proposers binds you -- you " +
			"are the last gate, and merging an edit launders it.",
		workSection(bp),
		lensSection(bp),
		fmt.Sprintf(
			"# WHAT YOU HAVE\n\n"+
				"%d rollout%s under the unmodified harness, and %d candidate "+
				"harnesses -- %d on the INV dimension (how the agent works) and %d on the DOM "+
				"dimension (what a practitioner knows). Each candidate was rolled out ONCE and you "+
				"have that rollout.\n\n"+
				"The candidates were sampled separately but share the same task, evidence and likely "+
				"model biases. Agreement is support, not independent proof; contradiction is a reason "+
				"to inspect the trajectories, not to vote.",
			k, pluralS, n, k, k,
		),
		fmt.Sprintf(
			"# HOW TO WEIGH THE EVIDENCE\n\n"+
				"The %d base rollout%s draws from ONE distribution -- "+
				"read them as a set, not as %d separate stories.\n\n"+
				"- A failure that repeats across the base set is a real property of the base harness "+
				"and the strongest thing you can act on. A defect in 1/%d is noise, and an edit "+
				"aimed at it is overfitting to one sample.\n"+
				"- Each candidate has ONE rollout, so a single good or bad outcome is weak evidence "+
				"either way. An edit earns its place when a SPECIFIC MOMENT in a trajectory shows "+
				"the mechanism -- 'this looks like good practice' is not evidence; name the moment.\n"+
				"- Judge the downside as heavily as the upside. The costliest failure on this work "+
				"is a run that produces nothing; an edit that helps one rollout and risks emptiness "+
				"elsewhere is a bad edit.\n"+
				"- IF ANY ROLLOUT ASSOCIATED WITH AN EDIT PRODUCED NOTHING, say so explicitly in "+
				"your notes and treat that edit as UNSAFE unless the rest of the evidence is "+
				"overwhelming. Never merge an edit from a non-delivering rollout without stating "+
				"why.",
			k, pluralVerb, k, k,
		),
		"# YOUR JOB\n\nCompose ONE harness. All of these are valid, judged only on what the " +
			"rollouts support:\n" +
			"- MERGE across candidates -- the expected outcome when an INV edit and a DOM edit each " +
			"earn their place. Resolve the overlaps rather than concatenating.\n" +
			"- ADOPT ONE WHOLESALE if a single candidate is simply the best state.\n" +
			"- KEEP_BASE.\n\n" + keepBaseBlock,
		parallelNote,
	}
	if ys := strings.TrimSpace(bp.Yardstick); ys != "" {
		parts = append(parts, "# WHAT GOOD PROCESS LOOKS LIKE HERE\n\n"+ys)
	}
	countEx := max(k-1, 2)
	parts = append(parts,
		AnswerFree,
		EvidenceBoundary,
		st.surfaceMD,
		fmt.Sprintf(
			"# NOTES FORMAT\n\n"+
				"In your single `<notes>` block, one line per decision, in this exact shape:\n\n"+
				"    kept|revised|dropped -> <which edit> -> <the trajectory moment or base-set "+
				"pattern that decided it, with counts where sets are involved, e.g. 'failed in "+
				"%d/%d base rollouts'>\n\n"+
				"A decision without evidence attached is a decision the next reader cannot audit.",
			countEx, k,
		),
	)
	return tidy(strings.Join(parts, "\n\n")), nil
}

func ttsAggregate(bp spec.BenchPrompts, st surfaceText, k int) string {
	n := 2 * k
	pluralS := ""
	if k > 1 {
		pluralS = "s"
	}
	parallelNote := ""
	if k > 1 {
		parallelNote = fmt.Sprintf(
			"You are one of %d synthesizers composing a final from this same evidence in "+
				"parallel, and you will not see the others. Do not aim for the consensus answer -- "+
				"commit to the harness you can defend.",
			k,
		)
	}
	parts := []string{
		"You are the integration judge and synthesizer. What you emit is what gets ADOPTED: it " +
			"runs on this task, and if selected it enters this area's library where later tasks read " +
			"it. Every rule that bound the candidate proposers binds you -- merging an edit does not " +
			"launder it.",
		workSection(bp),
		lensSection(bp),
		fmt.Sprintf(
			"# WHAT YOU HAVE\n\n"+
				"%d rollout%s of this task under the unmodified (base) harness, "+
				"and %d dimension-scoped candidate harnesses built on that same base -- %d on the "+
				"INVARIANT dimension (tool and procedure machinery) and %d on the DOMAIN dimension "+
				"(what a professional in this field knows). Each candidate was rolled out ONCE and you "+
				"have that rollout. All of it is in your workspace:\n\n"+
				"    context/task.md               the real task\n"+
				"    context/harness/              the base harness files, and the tree you edit\n"+
				"    context/rollouts/<label>.md   FULL trajectories, untruncated\n"+
				"    context/deliverables/         what each base rollout actually PRODUCED, one "+
				"entry per rollout\n"+
				"    context/pool/<label>/         one per candidate: `harness/` (its files), "+
				"`rollout.md`\n"+
				"                                  and `produced.md` (what its rollout delivered)\n"+
				"    context/library/              earlier tasks' adopted harnesses (browse INDEX.md)\n\n"+
				"Open what each side PRODUCED, not only its trajectory: judging an edit without reading "+
				"its product is guessing.",
			k, pluralS, n, k, k,
		),
		"# YOUR JOB\n\n" +
			"1. Judge each candidate edit from the evidence: did its rollout show it helped, hurt, " +
			"or did nothing versus the base rollouts? The task's user request is the yardstick -- " +
			"completeness against what was asked counts as much as correctness of what was " +
			"produced. An edit whose skill was never loaded or whose rule was ignored changed " +
			"nothing, whatever it says on paper.\n" +
			"2. Synthesize ONE final harness containing only what the evidence supports: merge the " +
			"good parts of both dimensions, resolve overlaps rather than concatenating, keep " +
			"always-on text tiny, and keep every retained skill's trigger line narrow. Adopting a " +
			"single candidate wholesale is valid when it is simply the best state.\n\n" +
			"KEEPING THE BASE UNCHANGED IS A VALID OUTCOME -- if no candidate demonstrably improved " +
			"on base, leave the tree as it is and say KEEP_BASE in your notes. " + keepBaseBlock,
		parallelNote,
	}
	if ys := strings.TrimSpace(bp.Yardstick); ys != "" {
		parts = append(parts, "# WHAT GOOD PROCESS LOOKS LIKE HERE\n\n"+ys)
	}
	parts = append(parts,
		AnswerFree,
		EvidenceBoundary,
		st.ttsSurface,
		"# NOTES FORMAT\n\n"+
			"In your single `<notes>` block, one line per decision:\n\n"+
			"    kept|revised|dropped -> <which edit> -> <the evidence: what the trajectories "+
			"showed, with counts where sets are involved>\n\n"+
			"A decision without evidence attached is a decision the next reader cannot audit.",
	)
	return tidy(strings.Join(parts, "\n\n"))
}

// ComposeRound builds the sequential checkpoint composition prompt (`c_t`) for round t of k.
func ComposeRound(bp spec.BenchPrompts, surfaceName string, t, k int) (string, error) {
	bp = bp.WithDefaults()
	st, err := resolveSurfaceText(surfaceName)
	if err != nil {
		return "", err
	}
	final := t >= k
	firstNote := ""
	if t == 1 {
		firstNote = "\n\nThis is the FIRST round, so the only evidence is the base rollouts and this round's two candidates."
	}
	jobHead := fmt.Sprintf("Compose checkpoint %d, which the next round will build on.\n", t)
	if final {
		jobHead = "Compose THE FINAL harness, from the WHOLE history rather than just this round.\n"
	}

	parts := []string{
		fmt.Sprintf("You are composing checkpoint %d of %d in a sequential adaptation loop.", t, k),
		workSection(bp),
		lensSection(bp),
		"# WHAT YOU HAVE\n\n" +
			"The rollouts under the unmodified harness (the shared evidence, which does not change " +
			"between rounds), this round's INV and DOM candidates with their rollouts, and every " +
			"earlier round's candidates, checkpoints and trajectories. The previous checkpoint's " +
			"own rollout is this round's on-policy evidence: it shows what the harness you are " +
			"editing actually does." + firstNote,
		"# YOUR JOB\n\n" + jobHead +
			"All of these are valid:\n" +
			"- MERGE across rounds -- including a candidate REJECTED earlier, if a later rollout " +
			"now argues for it.\n" +
			"- REPRODUCE an earlier checkpoint verbatim, if that state was simply the best one " +
			"and later rounds drifted away from it.\n" +
			"- ADOPT this round's best candidate.\n" +
			"- KEEP_BASE.\n\n" +
			keepBaseBlock +
			"\n\nHere `KEEP_BASE` means keep the CURRENT checkpoint in `context/harness/` " +
			"unchanged; it does not restore the original harness. In `<notes>`, identify which " +
			"rounds' edits survive and which were dropped or restored.",
		AnswerFree,
		EvidenceBoundary,
		st.surfaceMD,
	}
	return tidy(strings.Join(parts, "\n\n")), nil
}

// Select builds the substrate-free blind selection prompt over n anonymized candidates.
func Select(bp spec.BenchPrompts, n int, poolKind, assetsNote string) (string, error) {
	bp = bp.WithDefaults()
	if poolKind != "mixed" && poolKind != "finals" {
		return "", fmt.Errorf("prompts: unknown pool_kind %q; expected \"mixed\" or \"finals\"", poolKind)
	}
	if bp.PromptPack == "tts" {
		return ttsSelect(bp, n, poolKind, assetsNote), nil
	}

	poolBlock := PoolFinalsSelect
	if poolKind == "mixed" {
		poolBlock = PoolMixedSelect
	}
	lead := ""
	if sl := strings.TrimSpace(bp.SelectionLead); sl != "" {
		lead = "0. " + sl + "\n\n"
	}
	conf := ConformanceBlock
	if bp.SelectionConformance == "value_only" {
		conf = ""
	}
	vTail := ValueTail
	if bp.SelectionConformance == "full" {
		vTail = ""
	}

	parts := []string{
		fmt.Sprintf(
			"You are choosing which of %d candidate answers should be delivered to the person "+
				"who asked for this work.",
			n,
		),
		workSection(bp),
		lensSection(bp),
		poolBlock,
		"# WHAT YOU ARE LOOKING AT\n\n" +
			"    context/task.md              the request, verbatim\n" +
			"    context/source/             the material the work was done from\n" +
			fmt.Sprintf("    context/candidates/<id>.md  what that run PRODUCED -- the %s, rendered\n", bp.DeliverableWord) +
			assetsNote + "\n" +
			"You are choosing between ARTIFACTS. You are not told how any of them was produced and " +
			"you cannot see the runs that made them, so judge each one on what it is, against the " +
			"request and the source -- never on how impressive or thorough it sounds.",
		"# HOW TO DECIDE, IN THIS ORDER\n\n" +
			lead +
			fmt.Sprintf("1. DELIVERY. Is every %s named by the instructions present, at the requested path, in the requested form, with every named part?\n\n", bp.DeliverableWord) +
			conf +
			"3. FIDELITY. CHECK THE CLAIMS AGAINST `context/source/`, which holds the material the " +
			"work was done from. Open it and verify the facts, data, names, figures and constraints " +
			"a candidate asserts -- do not take its word for them, and do not settle for whether it " +
			"sounds authoritative. Reject invented specifics. Where candidates disagree, the source " +
			"decides it; where the source is silent, prefer the candidate that says so over the one " +
			"that fills the gap confidently.\n\n" +
			"4. INTERNAL CONSISTENCY. Does the artifact agree with itself? Totals that match their " +
			"rows, figures that agree between a summary and the table it summarises, " +
			"cross-references that resolve, counts that match the number of items actually present. " +
			"A number that contradicts another number in the same artifact is a defect even when you " +
			"cannot tell which one is wrong.\n\n" +
			"5. OPERATIONAL FITNESS. Is this the right kind of artifact, and can the intended person " +
			"or system actually use, run, open, import or act on it without reconstructing missing " +
			"work? Judge this as the requester's downstream consumer, not as a reviewer wanting to " +
			"be convinced -- an addition that helps a human read the file but breaks an importer is " +
			"a cost, not a benefit.\n\n" +
			"6. FINISH. No placeholders, TODOs, unresolved notes, broken references, empty required " +
			"fields, visibly incomplete sections, or content that does not match its declared format. " +
			"A renderer-truncation marker inserted for this comparison is not a defect in the original " +
			"artifact; judge only what is actually visible.\n\n" +
			vTail +
			"Length and polish are not merits in themselves. A shorter, correct, complete, " +
			"exactly-shaped answer beats a longer one with a gap or an embellishment.",
		checksSection(bp),
		AnswerFreeSelect,
		EvidenceBoundarySelect,
		"# OUTPUT FORMAT\n\nFirst the reasoning, then the choice as the very last thing:\n\n" +
			"<why>\nAt most 6 lines. Name the criterion that decided it, and the closest runner-up " +
			"with the specific thing that cost it the pick. If you rejected a candidate on " +
			"CONFORMANCE, say which field, column or section.\n</why>\n\n" +
			"```choice\n<the id of the single candidate to submit>\n```",
	}
	return tidy(strings.Join(parts, "\n\n")), nil
}

func ttsSelect(bp spec.BenchPrompts, n int, poolKind, assetsNote string) string {
	poolBlock := PoolFinalsSelect
	if poolKind == "mixed" {
		poolBlock = PoolMixedSelect
	}
	parts := []string{
		fmt.Sprintf(
			"You are choosing which of %d candidate ANSWERS to a workplace task should be "+
				"delivered to the person who asked for this work.",
			n,
		),
		workSection(bp),
		poolBlock,
		"# WHAT YOU ARE LOOKING AT\n\n" +
			"Each candidate is what one agent run produced for the SAME task, in full.\n\n" +
			"    context/task.md              the request, verbatim\n" +
			"    context/source/             the material the work was done from\n" +
			fmt.Sprintf("    context/candidates/<id>.md  what that run PRODUCED -- the %s, rendered\n", bp.DeliverableWord) +
			assetsNote + "\n" +
			"You are choosing between ARTIFACTS. You are not told how any of them was produced and " +
			"you cannot see the runs that made them, so judge each one on what it is, against the " +
			"request and the source -- never on how impressive or thorough it sounds.",
		"# HOW TO DECIDE, IN THIS ORDER\n\n" +
			fmt.Sprintf(
				"1. COVERAGE. Is every %s the instructions name present, and does "+
					"each contain every section, field, value or analysis they ask for? Count what the "+
					"request explicitly asks to be produced, computed, stated or explained, and prefer the "+
					"candidate that answers the most of those points.\n\n",
				bp.DeliverableWord,
			) +
			"2. CORRECTNESS. Are the values internally consistent -- totals matching their " +
			"components, figures agreeing between files, counts matching what the source actually " +
			"contains? Where candidates disagree on a number, check `context/source/` and prefer " +
			"the one whose derivation the material supports. Reject invented specifics; where the " +
			"source is silent, a candidate that says so is safer than one that fills the gap " +
			"confidently.\n\n" +
			"3. FIDELITY. Required formats, file names and structure, and no placeholder, TODO, " +
			"unresolved note, broken reference or empty required field. A renderer-truncation " +
			"marker inserted for this comparison is not a defect in the original artifact; judge " +
			"only what is actually visible.\n\n" +
			"Length and polish are not merits in themselves. The candidates are independent " +
			"attempts of differing quality, better than each other in different respects, and it is " +
			"entirely possible that the plainest one is the best answer. Pick the best available " +
			"answer, not the most elaborate one.",
		AnswerFreeSelect,
		EvidenceBoundarySelect,
		"# OUTPUT FORMAT\n\nFirst the reasoning, then the choice as the very last thing:\n\n" +
			"<why>\nAt most 5 lines. Name the criterion that decided it, and the closest runner-up " +
			"with the specific thing that cost it the pick.\n</why>\n\n" +
			"```choice\n<the id of the single candidate to submit>\n```",
	}
	return tidy(strings.Join(parts, "\n\n"))
}

// Experience builds the post-adoption reflection prompt eliciting `<edits>` and
// `<experience>` (or `NO_ENTRY`) records for the domain library.
func Experience(bp spec.BenchPrompts) string {
	bp = bp.WithDefaults()
	parts := []string{
		"You are reading the complete record of one improvement round: a base harness, the " +
			"edits proposed against it, the executions those edited harnesses produced, and which " +
			"output was finally submitted. Write two things for a library that future work in this " +
			"area reads before it makes its own edits.",
		workSection(bp),
		lensSection(bp),
		"# THE ADOPTED CANDIDATE IS NOT THE ONLY EVIDENCE\n\n" +
			"Selection compared DELIVERABLES with the harnesses hidden, so the choice says which " +
			"output read best -- not which edit worked. Treat every candidate as evidence. An edit " +
			"that appeared only in a rejected candidate may still be the one that changed behavior " +
			"for the better, and an edit inside the adopted candidate may have contributed nothing " +
			"to why it was adopted. Read the trajectories, not the verdict.",
		"# WHAT EACH EDIT DID\n\n" +
			"Diff every candidate harness against `context/base_harness/`. For each component any " +
			"candidate changed, write one row: the component, what the edit actually changed, the " +
			"observed difference in execution it produced, and a verdict.\n\n" +
			"Verdicts are `helped`, `hurt`, `no observed effect` and `confounded`. Use " +
			"`confounded` -- and prefer it -- whenever a candidate changed several components at " +
			"once and no execution isolates one of them, or when a single rollout is all that " +
			"stands behind the difference. A confounded row is a useful record; an invented " +
			"attribution poisons the library for every later task. Cite the run and the point in " +
			"the trajectory where behavior diverges. If two candidates changed the same component " +
			"in different ways, say which forms were tried and what each produced.",
		"# THE ONE LESSON THAT TRANSFERS\n\n" +
			"Now write at most one durable entry, and only if the edit rows support it.\n\n" +
			"The `cue` describes the SHAPE OF SITUATION the lesson applies to, so it can fire on a " +
			"different matter. Not this task's facts -- the pattern. The `lesson` is the operation " +
			"to perform on a harness, stated so it can be applied and checked, and it must name " +
			"the component it concerns.\n\n" +
			"Too generic is useless ('be thorough'); too specific never fires again ('the fee rose " +
			"to 250 on Jan 1'). Aim between: 'when an instrument performs several sequential acts " +
			"and one of them terminates the actor's own authority, order them so the terminating " +
			"act comes last'.\n\n" +
			"The `evidence` field cites the edit rows the lesson rests on. A lesson resting only " +
			"on `confounded` rows is a guess: narrow it to what the record does show, or decline. " +
			"Adoption alone never establishes that an edit helped or will transfer. If the record " +
			"shows no concrete, reusable execution contrast, write the single line NO_ENTRY in " +
			"place of the <experience> block -- the edit rows are still worth writing.",
		AnswerFree,
		EvidenceBoundary,
		"# OUTPUT FORMAT\n\n" +
			"<edits>\ncomponent: <name as it appears in the harness tree>\n" +
			"candidates: <the labels that carried this edit>\n" +
			"change: <what the edit did>\n" +
			"observed: <the execution difference, and where you saw it>\n" +
			"verdict: <helped|hurt|no observed effect|confounded>\n" +
			"(repeat these five lines for each changed component)\n</edits>\n\n" +
			"<experience>\ncue: <the shape of situation this applies to>\n" +
			"lesson: <the transferable operation, naming the component>\n" +
			"evidence: <the edit rows this rests on, and the execution contrast>\n" +
			"confidence: <high|medium|low, and why>\n</experience>",
	}
	return tidy(strings.Join(parts, "\n\n"))
}
