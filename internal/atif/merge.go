package atif

import "maps"

// Field-merge operators (RFC 0004): scalars and unkeyed arrays replace when
// present; typed sub-structs merge present fields; keyed catalogs upsert by
// name; extensions replace per namespace; append-only streams append.

func setStr(dst *string, v string) {
	if v != "" {
		*dst = v
	}
}

func setPtr[T any](dst **T, v *T) {
	if v != nil {
		c := *v
		*dst = &c
	}
}

func mergeExtensions(dst, src Extensions) Extensions {
	if len(src) == 0 {
		return dst
	}
	if dst == nil {
		dst = Extensions{}
	}
	maps.Copy(dst, src)
	return dst
}

func mergeError(dst, src *ErrorInfo) *ErrorInfo {
	if src == nil {
		return dst
	}
	if dst == nil {
		dst = &ErrorInfo{}
	} else {
		c := *dst
		dst = &c
	}
	setStr(&dst.Code, src.Code)
	setStr(&dst.Message, src.Message)
	dst.Extensions = mergeExtensions(dst.Extensions, src.Extensions)
	return dst
}

func mergePrincipal(dst, src *Principal) *Principal {
	if src == nil {
		return dst
	}
	if dst == nil {
		dst = &Principal{}
	}
	setStr(&dst.Identifier, src.Identifier)
	dst.Extensions = mergeExtensions(dst.Extensions, src.Extensions)
	return dst
}

func mergeSession(dst, src *Session) {
	setStr(&dst.Title, src.Title)
	dst.Principal = mergePrincipal(dst.Principal, src.Principal)
	if src.Tags != nil {
		dst.Tags = src.Tags
	}
	dst.Extensions = mergeExtensions(dst.Extensions, src.Extensions)
}

func mergeModel(dst, src *ModelMetadata) {
	setStr(&dst.Name, src.Name)
	setStr(&dst.Provider, src.Provider)
	setStr(&dst.Version, src.Version)
	setStr(&dst.ReasoningEffort, src.ReasoningEffort)
	if len(src.Parameters) > 0 {
		dst.Parameters = src.Parameters
	}
	dst.Extensions = mergeExtensions(dst.Extensions, src.Extensions)
}

func mergeAgent(dst, src *AgentMetadata) {
	setStr(&dst.Name, src.Name)
	setStr(&dst.Version, src.Version)
	setStr(&dst.Role, src.Role)
	setStr(&dst.Identifier, src.Identifier)
	setStr(&dst.SystemInstructions, src.SystemInstructions)
	if src.Model != nil {
		if dst.Model == nil {
			dst.Model = &ModelMetadata{}
		}
		mergeModel(dst.Model, src.Model)
	}
	for _, t := range src.Tools {
		replaced := false
		for i := range dst.Tools {
			if dst.Tools[i].Name == t.Name {
				dst.Tools[i] = t
				replaced = true
				break
			}
		}
		if !replaced {
			dst.Tools = append(dst.Tools, t)
		}
	}
	dst.Extensions = mergeExtensions(dst.Extensions, src.Extensions)
}

func mergeEnvironment(dst, src *Environment) {
	setStr(&dst.Name, src.Name)
	setStr(&dst.OS, src.OS)
	setStr(&dst.Arch, src.Arch)
	setStr(&dst.Cwd, src.Cwd)
	setStr(&dst.Shell, src.Shell)
	if src.VCS != nil {
		if dst.VCS == nil {
			dst.VCS = &VCSInfo{}
		}
		v, s := dst.VCS, src.VCS
		setStr(&v.System, s.System)
		setStr(&v.RepoURI, s.RepoURI)
		setStr(&v.RootDir, s.RootDir)
		setStr(&v.Branch, s.Branch)
		setStr(&v.Commit, s.Commit)
		setPtr(&v.Dirty, s.Dirty)
	}
	dst.Extensions = mergeExtensions(dst.Extensions, src.Extensions)
}

// mergeEnvironments upserts by name; unnamed incoming entries replace the list.
func mergeEnvironments(dst, src []Environment) []Environment {
	for _, e := range src {
		if e.Name == "" {
			return slicesCloneEnv(src)
		}
	}
	for _, e := range src {
		found := false
		for i := range dst {
			if dst[i].Name == e.Name {
				mergeEnvironment(&dst[i], &e)
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, e)
		}
	}
	return dst
}

func slicesCloneEnv(src []Environment) []Environment {
	out := make([]Environment, len(src))
	copy(out, src)
	return out
}

func mergeTrajectory(dst, src *Trajectory) {
	setStr(&dst.ParentTrajectoryID, src.ParentTrajectoryID)
	setStr(&dst.ParentReason, src.ParentReason)
	setStr(&dst.ParentEventID, src.ParentEventID)
	setStr(&dst.ParentActionID, src.ParentActionID)
	setStr(&dst.Version, src.Version)
	setStr(&dst.Title, src.Title)
	dst.Principal = mergePrincipal(dst.Principal, src.Principal)
	setStr(&dst.Status, src.Status)
	dst.Error = mergeError(dst.Error, src.Error)
	if src.Agent != nil {
		if dst.Agent == nil {
			dst.Agent = &AgentMetadata{}
		}
		mergeAgent(dst.Agent, src.Agent)
	}
	if src.Environments != nil {
		dst.Environments = mergeEnvironments(dst.Environments, src.Environments)
	}
	setPtr(&dst.FinalMetrics, src.FinalMetrics)
	if src.Tags != nil {
		dst.Tags = src.Tags
	}
	setStr(&dst.Notes, src.Notes)
	dst.Extensions = mergeExtensions(dst.Extensions, src.Extensions)
}

// mergeMetrics snapshot-replaces each present scalar field.
func mergeMetrics(dst, src *StepMetrics) {
	setPtr(&dst.InputTokens, src.InputTokens)
	setPtr(&dst.OutputTokens, src.OutputTokens)
	setPtr(&dst.CacheReadTokens, src.CacheReadTokens)
	setPtr(&dst.CacheWriteTokens, src.CacheWriteTokens)
	setPtr(&dst.ReasoningTokens, src.ReasoningTokens)
	setPtr(&dst.CostUSD, src.CostUSD)
	setStr(&dst.CostSource, src.CostSource)
	setPtr(&dst.RetryCount, src.RetryCount)
	setPtr(&dst.DurationMS, src.DurationMS)
	setStr(&dst.ResponseID, src.ResponseID)
	dst.Extensions = mergeExtensions(dst.Extensions, src.Extensions)
}

func mergeCanonical(dst, src *CanonicalAction) *CanonicalAction {
	if src == nil {
		return dst
	}
	if dst == nil || canonicalType(dst) != canonicalType(src) {
		c := *src
		return &c
	}
	c := *dst
	setStr(&c.Reason, src.Reason)
	if s := src.ShellCommand; s != nil && c.ShellCommand != nil {
		sc := *c.ShellCommand
		setStr(&sc.TaskID, s.TaskID)
		setStr(&sc.Cwd, s.Cwd)
		setStr(&sc.Command, s.Command)
		setPtr(&sc.ExitCode, s.ExitCode)
		setPtr(&sc.TimeoutSec, s.TimeoutSec)
		c.ShellCommand = &sc
	}
	if s := src.Subagent; s != nil && c.Subagent != nil {
		sa := *c.Subagent
		setStr(&sa.TrajectoryID, s.TrajectoryID)
		setStr(&sa.URI, s.URI)
		setStr(&sa.AgentName, s.AgentName)
		setStr(&sa.Prompt, s.Prompt)
		c.Subagent = &sa
	}
	if s := src.MessageSend; s != nil && c.MessageSend != nil {
		ms := *c.MessageSend
		setPtr(&ms.Sender, s.Sender)
		if s.Recipients != nil {
			ms.Recipients = s.Recipients
		}
		setPtr(&ms.Broadcast, s.Broadcast)
		setStr(&ms.TaskID, s.TaskID)
		setStr(&ms.ChannelID, s.ChannelID)
		setStr(&ms.ThreadID, s.ThreadID)
		setStr(&ms.MessageID, s.MessageID)
		setStr(&ms.Message, s.Message)
		c.MessageSend = &ms
	}
	if s := src.MessageRead; s != nil && c.MessageRead != nil {
		mr := *c.MessageRead
		setStr(&mr.ChannelID, s.ChannelID)
		setStr(&mr.ThreadID, s.ThreadID)
		if s.MessageIDs != nil {
			mr.MessageIDs = s.MessageIDs
		}
		if s.Senders != nil {
			mr.Senders = s.Senders
		}
		setPtr(&mr.Wait, s.Wait)
		c.MessageRead = &mr
	}
	if src.Extension != nil {
		e := *src.Extension
		c.Extension = &e
	}
	return &c
}

// mergeAction applies an R2 in-place update.
func mergeAction(dst, src *Action) {
	setStr(&dst.Type, src.Type)
	setStr(&dst.ParentActionID, src.ParentActionID)
	setStr(&dst.TaskID, src.TaskID)
	if src.Errored != nil && *src.Errored {
		dst.Errored = ptr(true) // sticky
	}
	if src.Error != nil {
		dst.Error = mergeError(dst.Error, src.Error)
		dst.Errored = ptr(true)
	}
	setStr(&dst.Name, src.Name)
	if len(src.Arguments) > 0 {
		dst.Arguments = src.Arguments
	}
	for _, p := range src.Output {
		dst.Output = appendPart(dst.Output, p)
	}
	setStr(&dst.StartTime, src.StartTime)
	dst.EndTime = later(dst.EndTime, src.EndTime)
	dst.Canonical = mergeCanonical(dst.Canonical, src.Canonical)
	if src.Metrics != nil {
		if dst.Metrics == nil {
			dst.Metrics = &StepMetrics{}
		}
		mergeMetrics(dst.Metrics, src.Metrics)
	}
	dst.Extensions = mergeExtensions(dst.Extensions, src.Extensions)
}
