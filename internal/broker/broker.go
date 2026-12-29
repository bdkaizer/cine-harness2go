// Package broker routes typed envelopes between agents over bounded Go
// channels in a star topology. One goroutine ([Broker.Run]) owns routing,
// sequence numbering, and the agent inbox channels; every envelope is
// persisted to a [Log] before it is delivered, so the log is always a
// superset of what any agent has received.
//
// Envelopes are deliberately small: bodies are capped at [MaxBodyBytes] and
// detail lives in the sender's ATIF journal, referenced by Envelope.Ref (an
// ATIF event_id).
//
// Taint isolation: a static [RouteTable] decides which kinds may flow between
// which roles. Grader verdicts ([KindVerdict]) can never be routed to the
// proposer, refiner, library, or worker roles; this is enforced both when the
// table is built and on every send.
package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync"
	"time"
)

// Kind is an envelope kind.
type Kind string

// Envelope kinds.
const (
	KindTask      Kind = "task"
	KindPatch     Kind = "patch"
	KindVerdict   Kind = "verdict"
	KindLesson    Kind = "lesson"
	KindControl   Kind = "control"
	KindHeartbeat Kind = "heartbeat"
)

var allKinds = []Kind{KindTask, KindPatch, KindVerdict, KindLesson, KindControl, KindHeartbeat}

// Role is an agent role.
type Role string

// Agent roles.
const (
	RoleOrchestrator Role = "orchestrator"
	RoleWorker       Role = "worker"
	RoleJudge        Role = "judge"
	RoleSelector     Role = "selector"
	RoleProposer     Role = "proposer"
	RoleRefiner      Role = "refiner"
	RoleLibrary      Role = "library"
)

// TaintedRoles may never receive grader verdicts (answer-free invariant).
var TaintedRoles = []Role{RoleWorker, RoleProposer, RoleRefiner, RoleLibrary}

// Limits.
const (
	MaxBodyBytes     = 4 << 10
	DefaultQueueSize = 64
	MaxQueueSize     = 4096
)

// Sentinel errors; inspect with errors.Is.
var (
	ErrForbiddenRoute = errors.New("broker: route not allowed")
	ErrUnknownAgent   = errors.New("broker: unknown agent")
	ErrQueueFull      = errors.New("broker: recipient queue full")
	ErrClosed         = errors.New("broker: closed")
	ErrInvalid        = errors.New("broker: invalid envelope")
)

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// Envelope is one routed message. ID, Seq, and SentAt are assigned by the
// broker; senders set From, To, Kind, and optionally Ref and Body.
type Envelope struct {
	ID        string          `json:"id"`
	SessionID string          `json:"session_id"`
	Seq       int64           `json:"seq"`
	SentAt    time.Time       `json:"sent_at"`
	From      string          `json:"from"`
	FromRole  Role            `json:"from_role"`
	To        string          `json:"to"`
	ToRole    Role            `json:"to_role"`
	Kind      Kind            `json:"kind"`
	Ref       string          `json:"ref,omitempty"`
	Body      json.RawMessage `json:"body,omitempty"`
}

// Log persists envelopes. Append must be durable before it returns; the
// broker calls it from its single routing goroutine.
type Log interface {
	Append(ctx context.Context, env Envelope) error
}

// RouteTable lists the kinds each sender role may send to each recipient role.
type RouteTable map[Role]map[Role][]Kind

// DefaultRoutes is the star topology used by mainline mode: the orchestrator
// fans tasks out and collects patches, heartbeats, verdicts, and lessons.
func DefaultRoutes() RouteTable {
	return RouteTable{
		RoleOrchestrator: {
			RoleWorker:   {KindTask, KindControl},
			RoleJudge:    {KindPatch, KindControl},
			RoleSelector: {KindPatch, KindVerdict, KindControl},
			RoleLibrary:  {KindLesson, KindControl},
		},
		RoleWorker:   {RoleOrchestrator: {KindPatch, KindHeartbeat, KindLesson}},
		RoleJudge:    {RoleOrchestrator: {KindVerdict, KindHeartbeat}},
		RoleSelector: {RoleOrchestrator: {KindPatch, KindHeartbeat}},
		RoleLibrary:  {RoleOrchestrator: {KindHeartbeat}},
	}
}

// Validate rejects unknown kinds and any route delivering verdicts to a
// tainted role.
func (rt RouteTable) Validate() error {
	for from, tos := range rt {
		for to, kinds := range tos {
			for _, k := range kinds {
				if !slices.Contains(allKinds, k) {
					return fmt.Errorf("%w: unknown kind %q", ErrForbiddenRoute, k)
				}
				if k == KindVerdict && slices.Contains(TaintedRoles, to) {
					return fmt.Errorf("%w: %s -> %s may not carry verdicts", ErrForbiddenRoute, from, to)
				}
			}
		}
	}
	return nil
}

func (rt RouteTable) allows(from, to Role, k Kind) bool {
	if k == KindVerdict && slices.Contains(TaintedRoles, to) {
		return false
	}
	return slices.Contains(rt[from][to], k)
}

// Config configures [New].
type Config struct {
	SessionID string
	Routes    RouteTable // nil selects DefaultRoutes
	Log       Log        // required
	QueueSize int        // per-agent inbox capacity; 0 selects DefaultQueueSize
	Now       func() time.Time
}

type agent struct {
	role  Role
	inbox chan Envelope
}

type sendReq struct {
	ctx   context.Context
	env   Envelope
	reply chan error
}

// Broker routes envelopes. Register agents, start Run in a goroutine owned by
// the caller, and cancel its context to shut down; Run closes every inbox on
// exit. All methods are safe for concurrent use.
type Broker struct {
	cfg  Config
	reqs chan sendReq
	done chan struct{}

	mu      sync.Mutex
	agents  map[string]*agent
	started bool
	stopped bool
	seq     int64
}

// New validates cfg and returns an idle broker.
func New(cfg Config) (*Broker, error) {
	if !nameRe.MatchString(cfg.SessionID) {
		return nil, fmt.Errorf("%w: session id %q", ErrInvalid, cfg.SessionID)
	}
	if cfg.Log == nil {
		return nil, fmt.Errorf("%w: nil log", ErrInvalid)
	}
	if cfg.Routes == nil {
		cfg.Routes = DefaultRoutes()
	}
	if err := cfg.Routes.Validate(); err != nil {
		return nil, err
	}
	switch {
	case cfg.QueueSize == 0:
		cfg.QueueSize = DefaultQueueSize
	case cfg.QueueSize < 0 || cfg.QueueSize > MaxQueueSize:
		return nil, fmt.Errorf("%w: queue size %d", ErrInvalid, cfg.QueueSize)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Broker{cfg: cfg, reqs: make(chan sendReq), done: make(chan struct{}), agents: map[string]*agent{}}, nil
}

// Register adds an agent and returns its receive-only inbox, which the broker
// closes when Run exits.
func (b *Broker) Register(name string, role Role) (<-chan Envelope, error) {
	if !nameRe.MatchString(name) {
		return nil, fmt.Errorf("%w: agent name %q", ErrInvalid, name)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.stopped {
		return nil, ErrClosed
	}
	if _, dup := b.agents[name]; dup {
		return nil, fmt.Errorf("%w: agent %q already registered", ErrInvalid, name)
	}
	a := &agent{role: role, inbox: make(chan Envelope, b.cfg.QueueSize)}
	b.agents[name] = a
	return a.inbox, nil
}

// Send routes env and returns once it has been logged and enqueued (or
// rejected). A full recipient inbox yields [ErrQueueFull] without logging, so
// senders observe back-pressure instead of blocking the broker.
func (b *Broker) Send(ctx context.Context, env Envelope) error {
	if len(env.Body) > MaxBodyBytes {
		return fmt.Errorf("%w: body exceeds %d bytes", ErrInvalid, MaxBodyBytes)
	}
	if len(env.Body) > 0 && !json.Valid(env.Body) {
		return fmt.Errorf("%w: body is not valid JSON", ErrInvalid)
	}
	if len(env.Ref) > 256 {
		return fmt.Errorf("%w: ref too long", ErrInvalid)
	}
	req := sendReq{ctx: ctx, env: env, reply: make(chan error, 1)}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case b.reqs <- req:
	case <-b.done:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
	// Once accepted, route never blocks, so wait for the definitive outcome:
	// returning ctx.Err() here could hide a delivered envelope and invite a
	// duplicate resend.
	return <-req.reply
}

// Run owns routing until ctx is cancelled. It may be called once.
func (b *Broker) Run(ctx context.Context) error {
	b.mu.Lock()
	if b.started {
		b.mu.Unlock()
		return fmt.Errorf("%w: Run called twice", ErrInvalid)
	}
	b.started = true
	b.mu.Unlock()
	defer b.shutdown()
	for {
		select {
		case <-ctx.Done():
			return nil
		case req := <-b.reqs:
			req.reply <- b.route(req.ctx, req.env)
		}
	}
}

func (b *Broker) shutdown() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.stopped = true
	close(b.done)
	for _, a := range b.agents {
		close(a.inbox)
	}
}

// route runs only on the Run goroutine, which is the sole writer to inboxes;
// receivers only drain, so a capacity check followed by a send cannot block.
func (b *Broker) route(ctx context.Context, env Envelope) error {
	b.mu.Lock()
	from, okF := b.agents[env.From]
	to, okT := b.agents[env.To]
	b.mu.Unlock()
	if !okF || !okT {
		return fmt.Errorf("%w: %s -> %s", ErrUnknownAgent, env.From, env.To)
	}
	if !b.cfg.Routes.allows(from.role, to.role, env.Kind) {
		return fmt.Errorf("%w: %s(%s) -> %s(%s) kind %s", ErrForbiddenRoute, env.From, from.role, env.To, to.role, env.Kind)
	}
	if len(to.inbox) >= cap(to.inbox) {
		return fmt.Errorf("%w: %s", ErrQueueFull, env.To)
	}
	b.seq++
	env.Seq = b.seq
	env.SessionID = b.cfg.SessionID
	env.ID = fmt.Sprintf("%s-%08d", b.cfg.SessionID, env.Seq)
	env.SentAt = b.cfg.Now().UTC()
	env.FromRole, env.ToRole = from.role, to.role
	if err := b.cfg.Log.Append(ctx, env); err != nil {
		b.seq-- // nothing delivered; keep sequence gap-free
		return fmt.Errorf("broker: log envelope: %w", err)
	}
	to.inbox <- env
	return nil
}
