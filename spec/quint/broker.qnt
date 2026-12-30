// -*- mode: Bluespec; -*-
// Agent broker, mailbox leases, and journal ingest (internal/broker, internal/mailbox).
//
// Invariants:
//   NoVerdictToTainted     verdicts never reach worker/proposer/refiner/library
//   EveryDeliveredLogged   every delivered envelope was logged first
//   QueuesBounded          inbox length never exceeds capacity (back-pressure)
//   AtMostOneLeaseHolder   a task has at most one live lease holder
//   NoZombieRenewal        stalled, wall-capped, or canceled leases never extend expiry
//   IngestIdempotent       replaying a journal twice equals replaying it once
module broker {
  type Role = Orchestrator | Worker | Judge | Selector | Proposer | Refiner | Library
  type Kind = KTask | KPatch | KVerdict | KLesson | KControl | KHeartbeat

  type Envelope = { seq: int, src: str, dst: str, kind: Kind }

  pure val CAPACITY: int = 2

  pure def tainted(r: Role): bool =
    r == Worker or r == Proposer or r == Refiner or r == Library

  // DefaultRoutes() in internal/broker/broker.go.
  pure def allowed(fr: Role, rc: Role, k: Kind): bool =
    if (k == KVerdict and tainted(rc)) false
    else if (fr == Orchestrator and rc == Worker) (k == KTask or k == KControl)
    else if (fr == Orchestrator and rc == Judge) (k == KPatch or k == KControl)
    else if (fr == Orchestrator and rc == Selector) (k == KPatch or k == KVerdict or k == KControl)
    else if (fr == Orchestrator and rc == Library) (k == KLesson or k == KControl)
    else if (fr == Worker and rc == Orchestrator) (k == KPatch or k == KHeartbeat or k == KLesson)
    else if (fr == Judge and rc == Orchestrator) (k == KVerdict or k == KHeartbeat)
    else if (fr == Selector and rc == Orchestrator) (k == KPatch or k == KHeartbeat)
    else if (fr == Library and rc == Orchestrator) k == KHeartbeat
    else false

  type BrokerState = {
    roles: str -> Role,
    seq: int,
    logged: Set[Envelope],
    delivered: Set[Envelope],     // ever enqueued to an inbox
    inbox: str -> List[Envelope],
  }

  pure def initBroker(roles: str -> Role): BrokerState = {
    roles: roles,
    seq: 0,
    logged: Set(),
    delivered: Set(),
    inbox: roles.keys().mapBy(_ => List()),
  }

  // Broker.route: reject unknown/forbidden/full; otherwise log, then enqueue.
  pure def send(s: BrokerState, src: str, dst: str, k: Kind): BrokerState =
    if (not(s.roles.keys().contains(src)) or not(s.roles.keys().contains(dst))) s
    else if (not(allowed(s.roles.get(src), s.roles.get(dst), k))) s
    else if (s.inbox.get(dst).length() >= CAPACITY) s
    else
      val env = { seq: s.seq + 1, src: src, dst: dst, kind: k }
      {
        ...s,
        seq: s.seq + 1,
        logged: s.logged.union(Set(env)),
        delivered: s.delivered.union(Set(env)),
        inbox: s.inbox.set(dst, s.inbox.get(dst).append(env)),
      }

  pure def drain(s: BrokerState, who: str): BrokerState =
    if (not(s.inbox.keys().contains(who)) or s.inbox.get(who).length() == 0) s
    else { ...s, inbox: s.inbox.set(who, s.inbox.get(who).tail()) }

  pure def noVerdictToTainted(s: BrokerState): bool =
    s.delivered.forall(e => not(e.kind == KVerdict and tainted(s.roles.get(e.dst))))

  pure def everyDeliveredLogged(s: BrokerState): bool = s.delivered.subseteq(s.logged)

  pure def queuesBounded(s: BrokerState): bool =
    s.inbox.keys().forall(a => s.inbox.get(a).length() <= CAPACITY)

  // --- Mailbox leases & activity-gated supervision (internal/mailbox) ---
  type Lease = {
    holder: str,
    acquired: int,
    expires: int,
    lastActivity: int,
    lastRenewed: int,
    released: bool,
    canceled: bool,
  }
  type LeaseState = { now: int, ttl: int, stallWindow: int, maxWall: int, leases: str -> Lease }

  pure def initLeases(tasks: Set[str], ttl: int, stallWindow: int, maxWall: int): LeaseState = {
    now: 0,
    ttl: ttl,
    stallWindow: stallWindow,
    maxWall: maxWall,
    leases: tasks.mapBy(_ => {
      holder: "",
      acquired: 0,
      expires: 0,
      lastActivity: 0,
      lastRenewed: 0,
      released: true,
      canceled: false,
    }),
  }

  pure def live(l: Lease, now: int): bool =
    not(l.released) and not(l.canceled) and now < l.expires

  pure def withinWatchdog(s: LeaseState, l: Lease): bool =
    (s.now - l.lastActivity <= s.stallWindow) and (s.now - l.acquired < s.maxWall)

  // Claim succeeds only when no live lease exists (released, canceled, or expired).
  pure def claim(s: LeaseState, task: str, who: str): LeaseState =
    if (live(s.leases.get(task), s.now)) s
    else {
      ...s,
      leases: s.leases.set(task, {
        holder: who,
        acquired: s.now,
        expires: s.now + s.ttl,
        lastActivity: s.now,
        lastRenewed: s.now,
        released: false,
        canceled: false,
      }),
    }

  // Observable tool/subprocess/model activity advances lastActivity for a live holder.
  pure def touchActivity(s: LeaseState, task: str, who: str): LeaseState =
    val l = s.leases.get(task)
    if (l.holder == who and live(l, s.now)) { ...s, leases: s.leases.set(task, { ...l, lastActivity: s.now }) }
    else s

  // Client-context supervisor renews only while live and within stallWindow & maxWall.
  pure def renew(s: LeaseState, task: str, who: str): LeaseState =
    val l = s.leases.get(task)
    if (l.holder == who and live(l, s.now) and withinWatchdog(s, l))
      { ...s, leases: s.leases.set(task, { ...l, expires: s.now + s.ttl, lastRenewed: s.now }) }
    else s

  // Coordinator cancellation revokes a held lease immediately in-place.
  pure def cancelLease(s: LeaseState, task: str): LeaseState =
    val l = s.leases.get(task)
    if (not(l.released) and not(l.canceled))
      { ...s, leases: s.leases.set(task, { ...l, canceled: true, expires: s.now }) }
    else s

  // Watchdog trip (stall or hard wall-clock cap) releases the lease for immediate reclaim.
  pure def reapStalled(s: LeaseState, task: str, who: str): LeaseState =
    val l = s.leases.get(task)
    if (l.holder == who and live(l, s.now) and not(withinWatchdog(s, l)))
      { ...s, leases: s.leases.set(task, { ...l, released: true, expires: s.now }) }
    else s

  pure def release(s: LeaseState, task: str, who: str): LeaseState =
    val l = s.leases.get(task)
    if (l.holder == who and not(l.released) and not(l.canceled))
      { ...s, leases: s.leases.set(task, { ...l, released: true, expires: s.now }) }
    else s

  pure def tick(s: LeaseState): LeaseState = { ...s, now: s.now + 1 }

  pure def liveHolders(s: LeaseState, task: str): Set[str] =
    if (live(s.leases.get(task), s.now)) Set(s.leases.get(task).holder) else Set()

  pure def atMostOneLeaseHolder(s: LeaseState): bool =
    s.leases.keys().forall(t => liveHolders(s, t).size() <= 1)

  // Every live lease's most recent renewal satisfied both stallWindow and maxWall,
  // bounding total lifetime strictly by acquired + maxWall - 1 + ttl.
  pure def noZombieRenewal(s: LeaseState): bool =
    s.leases.keys().forall(t =>
      val l = s.leases.get(t)
      not(live(l, s.now)) or (
        l.lastRenewed - l.lastActivity <= s.stallWindow
        and l.lastRenewed - l.acquired < s.maxWall
        and l.expires <= l.acquired + s.maxWall - 1 + s.ttl
      )
    )

  // --- Journal ingest (broker.IngestJournal): INSERT OR IGNORE keyed by seq ---
  pure def ingest(db: Set[int], journal: List[Envelope]): Set[int] =
    journal.foldl(db, (acc, e) => acc.union(Set(e.seq)))

  pure def ingestIdempotent(db: Set[int], journal: List[Envelope]): bool =
    ingest(ingest(db, journal), journal) == ingest(db, journal)

  // --- State machine for simulation (`quint run --invariant=Inv spec/quint/broker.qnt`) ---
  pure val AGENTS: str -> Role = Map("orch" -> Orchestrator, "w1" -> Worker, "judge" -> Judge, "lib" -> Library)
  pure val TASKS: Set[str] = Set("t1", "t2")
  pure val NODES: Set[str] = Set("n1", "n2")

  var b: BrokerState
  var ls: LeaseState

  action init = all {
    b' = initBroker(AGENTS),
    ls' = initLeases(TASKS, 3, 2, 6),
  }

  action step = any {
    nondet src = AGENTS.keys().oneOf()
    nondet dst = AGENTS.keys().oneOf()
    nondet k = Set(KTask, KPatch, KVerdict, KLesson, KControl, KHeartbeat).oneOf()
    all { b' = send(b, src, dst, k), ls' = ls },
    nondet who = AGENTS.keys().oneOf()
    all { b' = drain(b, who), ls' = ls },
    nondet t = TASKS.oneOf()
    nondet n = NODES.oneOf()
    any {
      all { b' = b, ls' = claim(ls, t, n) },
      all { b' = b, ls' = touchActivity(ls, t, n) },
      all { b' = b, ls' = renew(ls, t, n) },
      all { b' = b, ls' = reapStalled(ls, t, n) },
      all { b' = b, ls' = cancelLease(ls, t) },
      all { b' = b, ls' = release(ls, t, n) },
    },
    all { b' = b, ls' = tick(ls) },
  }

  val Inv: bool =
    noVerdictToTainted(b)
    and everyDeliveredLogged(b)
    and queuesBounded(b)
    and atMostOneLeaseHolder(ls)
    and noZombieRenewal(ls)
}
