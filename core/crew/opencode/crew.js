// AutoDoc's crew waker for OpenCode, the part both of its plugin shapes share
// (docs/decisions/crew.md#wakers-and-the-wake-scheduler): OpenCode 1 loads it through index.js, in
// the agent's own opencode process; OpenCode 2 through tui.js, in the agent's own TUI. Each gives it
// a host: how that OpenCode reads a session, starts a turn in one, shows one and logs. In that
// process it:
//   - registers the session the agent chats in with AutoDoc (`autodoc crew endpoint --opencode
//     <session>`), at each new top-level session it chats in (a subagent's is not one);
//   - raises the session's attention in AutoDoc when a registration fails, so the window shows why
//     the agent can't be woken;
//   - reports the agent's permission prompts: one showing raises the session's permission attention
//     in AutoDoc, saying what it asks, and the last one answered clears it; and says it is alive
//     every 5 s, so a window presses Enter into the agent only while it reports, and no prompt is
//     there to approve;
//   - listens on a unix socket, named by its pid, in a folder of its own that no one else can reach;
//     asked to wake its session, it shows it, or another of the agent's own the host names (target),
//     and starts a turn there with the fixed notice below (a busy session takes it in at its next
//     step), and answers one line.
// It never wakes with text it is sent, nor for any session but its own: any process of the user can
// connect, and the worst it can do is a spurious "mail is waiting", in a session made for it when
// the TUI shows none (target). It does nothing outside an
// AutoDoc crew session ($AUTODOC_CREW_CONTEXT), nor in an opencode started under one that does
// ($AUTODOC_CREW_WAKER, which names the process that wakes the session): one plugin per session
// wakes it.
import { chmodSync, lstatSync, mkdirSync, unlinkSync } from "node:fs";

// The wake's text is one of two fixed notices, by the session's mail mode, which crew setup puts in
// $AUTODOC_CREW_MAIL_VIA: NOTICE_MCP (crew.WakeNoticeMCP) on MCP mail, where the agent has the
// autodoc server's tools, else NOTICE (crew.WakeNotice), its CLI. A cell holds each the same as its
// Go twin.
export const NOTICE = "[AutoDoc mail] Mail is waiting for you. Run: autodoc mail receive (not SendMessage)";
export const NOTICE_MCP = "[AutoDoc mail] Mail is waiting for you: call mail_receive, a tool of the autodoc MCP server, with no arguments, until more is false (not SendMessage).";
const MAX_REQUEST = 1024;

export const alive = (pid) => {
  try {
    process.kill(pid, 0);
    return true;
  } catch (e) {
    return e.code === "EPERM";
  }
};

// socketDir is the plugin's folder, made 0700, or null when it is not one only this user can reach.
const socketDir = () => {
  const uid = process.getuid();
  let dir = `/tmp/autodoc-opencode-${uid}`;
  try {
    if (lstatSync(`/run/user/${uid}`).isDirectory()) dir = `/run/user/${uid}/autodoc-opencode`;
  } catch {}
  try {
    mkdirSync(dir, { mode: 0o700 });
  } catch (e) {
    if (e.code !== "EEXIST") return null;
  }
  const st = lstatSync(dir);
  if (!st.isDirectory() || st.uid !== uid || (st.mode & 0o077) !== 0) return null;
  return dir;
};

// REGISTER_MS bounds one registration attempt, the session check and the CLI's run together: a
// daemon that takes the connection and never answers must not hold registration forever.
const REGISTER_MS = 15000;

// aborted rejects once signal aborts, so an await on something that ignores signal still ends.
const aborted = (signal) =>
  new Promise((_, reject) => {
    if (signal.aborted) return reject(new Error("aborted"));
    signal.addEventListener("abort", () => reject(new Error("aborted")), { once: true });
  });

// RESUMES are opencode's flags that start it on a session it already has: that one is the agent's, and
// the plugin makes none at load.
const RESUMES = new Set(["-c", "--continue", "-s", "--session", "--fork"]);
export const resumed = (argv) => argv.some((a) => RESUMES.has(a.split("=")[0]));

// cliFlag is the value opencode's command line argv gives one of flags (`--model v`, `--model=v`,
// `-m v`), or null for none.
const cliFlag = (argv, flags) => {
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    for (const f of flags) {
      const v = a === f ? argv[i + 1] : a.startsWith(`${f}=`) ? a.slice(f.length + 1) : null;
      if (typeof v === "string" && v !== "") return v;
    }
  }
  return null;
};

// cliModel is the model opencode was started with (`--model provider/model`, `--model=…`, `-m …`), as
// a prompt names one, or null for none. A wake names it where a prompt can: a session the plugin
// made at load has had no message, and a prompt that names no model runs on the configured default,
// which may not be the one the agent was started on (or one that can answer at all).
export const cliModel = (argv) => {
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    let v = null;
    if (a === "--model" || a === "-m") v = argv[i + 1];
    else if (a.startsWith("--model=")) v = a.slice("--model=".length);
    else if (a.startsWith("-m=")) v = a.slice("-m=".length);
    if (typeof v !== "string") continue;
    const slash = v.indexOf("/");
    if (slash > 0 && slash < v.length - 1) return { providerID: v.slice(0, slash), modelID: v.slice(slash + 1) };
  }
  return null;
};

// cliAgent is the agent opencode was started with (`--agent name`, `--agent=name`), or null for none.
export const cliAgent = (argv) => cliFlag(argv, ["--agent"]);

// WAKE_ERROR_MS is how long after a wake a session's failed turn is taken for the woken turn's own:
// the turn the notice starts runs at once, or at a busy session's next step.
const WAKE_ERROR_MS = 120000;

// HEARTBEAT_MS is how often the plugin says it is alive: well within AutoDoc's 15 s, past which a
// reporter is taken for gone.
const HEARTBEAT_MS = 5000;

// TARGET_MS bounds the host's choice of the session a wake goes to (target), well within the 10 s the
// daemon gives a wake: past it, the wake goes to the session AutoDoc named.
const TARGET_MS = 2000;

// HOLDER names, for the whole process, the plugin that last bound this process's socket, as what
// makes it give the socket up.
const HOLDER = Symbol.for("autodoc.crew.socket");

// startCrew starts the waker in this process, for host, and answers its handle; null when it does
// nothing here: outside a crew session, under the session's own opencode, or with no folder for its
// socket that only this user can reach. host is this OpenCode's side of it:
//
//   log(level, message)   tell the user or OpenCode's log (level "warn" or "error")
//   info(id, signal)      the session id as { parentID }, or null when there is none
//   prompt(id, text)      start a turn in session id with that text; true once it is asked for
//   show(id)              show session id in the TUI, if this OpenCode can
//   target(id, signal)    the session a wake for session id goes to: id, or another of the agent's
//                         own. Without it, and when it fails or takes too long, id: signal says
//                         that its answer isn't waited for any more
//   registered(id)        session id is the one registered now; what it does with it is its own
//
// The last two are a host's to leave out.
// The handle is what the host tells it: chat (the agent chats in a session), want (a session the
// host made or found for it), permissionAsked and permissionReplied, turnFailed and turnCompleted
// (a turn of a session ended), and dispose.
export const startCrew = (host, options = {}) => {
  if (!process.env.AUTODOC_CREW_CONTEXT) return null;
  const holder = Number(process.env.AUTODOC_CREW_WAKER);
  if (holder && holder !== process.pid && alive(holder)) return null; // started under the session's own opencode
  process.env.AUTODOC_CREW_WAKER = String(process.pid);
  const registerMs = Number(options.registerMs) || REGISTER_MS;
  const notice = process.env.AUTODOC_CREW_MAIL_VIA === "mcp" ? NOTICE_MCP : NOTICE;
  const targetMs = Number(options.targetMs) || TARGET_MS;
  let wokeAt = 0; // when the last wake's turn was started (turnFailed, turnCompleted)
  let woken = null; // the session that turn is in: the one registered, or the one target named
  // later is a session target named that is not the one registered: it is registered once the woken
  // turn has completed. At once, AutoDoc would ring again: a session newly registered is told of mail
  // not received yet, and the notice has only just been given. laterFrom is the session asked for when
  // it was named: once the user has chatted in another since, that one is the one to register.
  let later = null;
  let laterFrom = null;
  let wakeRaised = false; // whether a woken turn's failure raised the session's attention
  const log = (level, message) =>
    Promise.resolve()
      .then(() => host.log(level, message))
      .catch(() => {});
  const dir = socketDir();
  if (!dir) {
    log("error", "no socket folder only this user can reach: AutoDoc can't wake this session");
    return null;
  }
  const path = `${dir}/${process.pid}.sock`;
  // a plugin loaded again in the same process binds the same path anew: the one before it gives its
  // socket up first, since closing a socket later would take the path's file with it
  try {
    globalThis[HOLDER]?.release();
  } catch {}
  try {
    unlinkSync(path); // this pid's own, left by a process that held it before: never another's
  } catch {}
  // Registration is one owned lifecycle: one worker at a time, always toward the latest top-level
  // session the agent chats in (desired), so the last endpoint written is the latest's. Each
  // registration that succeeds is published (session, the one the plugin wakes): run one at a
  // time, the plugin's session is always the daemon's last stored endpoint, even when a later one
  // then fails. Each attempt is bounded, owns its child, and is cancelled by dispose; after a
  // failure, the session's next message tries again.
  let session = null; // the session registered with AutoDoc, the one a wake may name
  let desired = null; // the latest top-level session asked for
  let worker = null; // the running registration, if any
  let attemptAbort = null; // cancels the running attempt
  let disposed = false;
  const reply = (s, answer) => {
    s.write(JSON.stringify(answer) + "\n");
    s.end();
  };
  // choose is the session a wake for session id goes to: the host's choice, within targetMs, else id.
  const choose = async (id) => {
    if (!host.target) return id;
    const ac = new AbortController();
    let timer;
    try {
      const late = new Promise((done) => (timer = setTimeout(() => done(ac.abort()), targetMs)));
      return (await Promise.race([host.target(id, ac.signal), late])) || id;
    } catch {
      return id;
    } finally {
      clearTimeout(timer);
    }
  };
  const server = Bun.listen({
    unix: path,
    socket: {
      open(s) {
        s.data = { buf: "", done: false };
      },
      data(s, chunk) {
        if (s.data.done) return;
        s.data.buf += chunk.toString();
        if (s.data.buf.length > MAX_REQUEST) {
          s.data.done = true;
          return reply(s, { ok: false, refused: "the request is too long" });
        }
        const nl = s.data.buf.indexOf("\n");
        if (nl < 0) return; // only a whole line is acted on
        s.data.done = true;
        let req;
        try {
          req = JSON.parse(s.data.buf.slice(0, nl));
        } catch {
          return reply(s, { ok: false, refused: "the request is not JSON" });
        }
        if (!session || req?.session !== session) return reply(s, { ok: false, refused: "not this plugin's session" });
        // the wake's time is taken before the turn is asked for: a model that refuses it at once
        // can say so before the prompt's answer comes, and must still be the wake's
        let at = 0;
        const failed = () => {
          if (at && wokeAt === at) {
            wokeAt = 0; // no turn started: no failure of its to wait for
            later = null;
          }
          reply(s, { ok: false, error: "the prompt failed" });
        };
        // asked is the session the request names, the one registered as it came: while the host
        // chooses, the user may chat in another, which is then the one registered
        const asked = session;
        choose(asked)
          .then((id) => {
            try {
              Promise.resolve(host.show(id)).catch(() => {}); // the turn the notice starts is the one the user sees
            } catch {}
            woken = id;
            later = id === asked || id === session ? null : id;
            laterFrom = desired;
            at = wokeAt = Date.now();
            return host.prompt(id, notice);
          })
          .then((ok) => (ok ? reply(s, { ok: true }) : failed()), failed);
      },
      error() {},
    },
  });
  chmodSync(path, 0o600);
  // release closes the socket and takes its file away, once, and only while the path is this
  // plugin's: the last to have bound it
  let released = false;
  const mine = {
    release: () => {
      if (released) return;
      released = true;
      try {
        server.stop(true);
      } catch {}
      if (globalThis[HOLDER] !== mine) return;
      delete globalThis[HOLDER];
      try {
        unlinkSync(path);
      } catch {}
    },
  };
  globalThis[HOLDER] = mine;
  process.on("exit", mine.release);
  // crewAttention runs `autodoc crew attention <args>`, one run after another (so a clear never
  // overtakes the raise before it), each bounded as a registration is. It answers how the run
  // ended: null when it exited 0, else what failed (its exit and the start of its stderr).
  let attentionRuns = Promise.resolve();
  const crewAttention = (...args) => {
    const run = attentionRuns.then(
      () =>
        new Promise((done) => {
          // a heartbeat still waiting its turn when dispose came says nothing: the plugin has gone
          if (disposed && args[0] === "alive") return done(null);
          let p;
          try {
            p = Bun.spawn(["autodoc", "crew", "attention", ...args], {
              env: process.env,
              stdin: "ignore",
              stdout: "ignore",
              stderr: "pipe",
            });
          } catch (e) {
            return done(String(e).slice(0, 300));
          }
          const timer = setTimeout(() => p.kill(), registerMs);
          const said = new Response(p.stderr).text().catch(() => "");
          p.exited
            .finally(() => clearTimeout(timer))
            .then(
              async (code) => done(code === 0 ? null : `exit ${code}: ${(await said).trim().slice(0, 300)}`),
              (e) => done(String(e).slice(0, 300)),
            );
        }),
    );
    attentionRuns = run;
    return run;
  };
  // attend runs an attention whose failure is only logged.
  const attend = (...args) =>
    crewAttention(...args).then((failed) => {
      if (failed) log("warn", `the session's attention (${args[0]}) failed: ${failed}`);
    });
  // the reporter's heartbeat: while the plugin runs it says so every heartbeatMs, so AutoDoc trusts
  // this session's prompts as reported (crew.list's prompts_reported) only while it does. A failing
  // heartbeat is logged once, not every heartbeatMs, and again only if it fails anew after one went
  // through.
  const heartbeatMs = options.heartbeatMs ?? HEARTBEAT_MS;
  let heartbeatFailing = false;
  const beat = () =>
    crewAttention("alive").then((failed) => {
      if (failed && !heartbeatFailing) {
        log("warn", `AutoDoc doesn't hear this session's heartbeat (autodoc crew attention alive ${failed}): its prompts read as unreported, so a window won't press Enter into it`);
      }
      heartbeatFailing = Boolean(failed);
    });
  const heartbeat = heartbeatMs > 0 ? setInterval(beat, heartbeatMs) : null;
  heartbeat?.unref?.();
  // attention tells AutoDoc's window that this session can't be woken, and why.
  const attention = (why) => attend("raise", "blocked", `AutoDoc can't wake this OpenCode session: ${why}`);
  // asking are the permission prompts the agent shows now, by request: the first raises the
  // session's permission attention, saying what it asks; the last one answered clears it. A window
  // presses Enter into this agent only while none is showing (crew.list's prompts_reported).
  const asking = new Map();
  const permissionAsked = (id, what) => {
    if (disposed || !id || asking.has(id)) return;
    asking.set(id, true);
    if (asking.size === 1) attend("raise", "permission", String(what ?? "").slice(0, 300) || "a permission");
  };
  const permissionReplied = (id) => {
    if (disposed) return;
    if (asking.delete(id) && asking.size === 0) attend("clear");
  };
  // a woken turn whose model refused it (no credits, no such model) did nothing: the wake was
  // accepted, so AutoDoc would wait on a receive that never comes. The session's failed turn, within
  // WAKE_ERROR_MS of a wake, raises its attention, saying what the model said; the next turn the
  // model completes clears it, unless a permission prompt shows. The woken turn's own end ends the
  // wake: a turn the user stopped raises nothing, and once the woken turn has completed, a later
  // turn's failure is not the wake's.
  const turnFailed = (sessionID, said, stopped = false) => {
    if (disposed || !sessionID || sessionID !== woken || !wokeAt || Date.now() - wokeAt >= WAKE_ERROR_MS) return;
    wokeAt = 0;
    later = null; // its next message registers it
    if (stopped) return; // the user stopped it: nothing waits on AutoDoc
    wakeRaised = true;
    attention(`the woken session's model refused the wake: ${String(said ?? "an error").slice(0, 200)}`);
  };
  const turnCompleted = (sessionID) => {
    if (disposed || !sessionID || (sessionID !== session && sessionID !== woken)) return;
    if (sessionID === woken) wokeAt = 0;
    if (sessionID === later) {
      later = null;
      if (desired === laterFrom) want(sessionID);
    }
    if (wakeRaised && asking.size === 0) {
      wakeRaised = false;
      attend("clear");
    }
  };
  // attempt registers id, within registerMs: "ok", "child" (a subagent's session, never the
  // agent's), or "failed". The child it starts is its own: killed at the bound or on dispose, and
  // waited for, so none outlives the attempt.
  const attempt = async (id) => {
    const ac = new AbortController();
    attemptAbort = ac;
    const timer = setTimeout(() => ac.abort(), registerMs);
    let p = null;
    try {
      const get = Promise.resolve().then(() => host.info(id, ac.signal));
      get.catch(() => {}); // one that loses the race to the bound rejects later, unheard
      const info = await Promise.race([get, aborted(ac.signal)]);
      if (!info) return "failed";
      if (info.parentID) return "child";
      // env: the process's environment as it is now ($AUTODOC_CREW_CONTEXT, and PATH as opencode left
      // it), which Bun then resolves autodoc in: without it, Bun looks in the PATH it started with
      p = Bun.spawn(["autodoc", "crew", "endpoint", "--opencode", id], {
        env: process.env,
        stdin: "ignore",
        stdout: "ignore",
        stderr: "pipe",
      });
      ac.signal.addEventListener("abort", () => p.kill(), { once: true });
      if (ac.signal.aborted) p.kill();
      const [why, code] = await Promise.all([new Response(p.stderr).text().catch(() => ""), p.exited]);
      if (code === 0 && !ac.signal.aborted) return "ok";
      if (disposed) return "failed";
      const reason = ac.signal.aborted ? "no answer in time" : why.trim().slice(0, 300);
      log("warn", `registering the session with AutoDoc failed: ${reason}`);
      attention(`registering it failed: ${reason}`);
      return "failed";
    } catch (e) {
      if (p) {
        p.kill();
        await p.exited.catch(() => {});
      }
      if (disposed) return "failed";
      const reason = ac.signal.aborted ? "no answer in time" : String(e).slice(0, 300);
      log("warn", `registering the session with AutoDoc failed: ${reason}`);
      attention(`registering it failed: ${reason}`);
      return "failed";
    } finally {
      clearTimeout(timer);
      if (attemptAbort === ac) attemptAbort = null;
    }
  };
  const run = async () => {
    while (!disposed && desired && desired !== session) {
      const target = desired;
      const r = await attempt(target);
      if (disposed) return;
      if (r === "ok") {
        session = target; // as the daemon now has it: the loop goes on to the latest
        Promise.resolve()
          .then(() => host.registered?.(target))
          .catch(() => {});
      }
      if (r === "child" && desired === target) desired = session;
      if (r === "failed" && desired === target) return; // its next message tries again
    }
  };
  const want = (id) => {
    desired = id;
    if (!worker)
      worker = run()
        .catch((e) => log("warn", `registration stopped: ${String(e).slice(0, 300)}`))
        .finally(() => {
          worker = null;
        });
  };
  return {
    log,
    // want heads the registration for session id, one the host made or found for the agent.
    want: (id) => {
      if (!disposed && id) want(id);
    },
    // chat is the agent chatting in session id: the registration heads for it, unless it does already.
    chat: (id) => {
      if (disposed || !id) return;
      // the session the registration heads for: the running one's while one runs (a switch back to
      // the registered session must still turn it back), else the one registered
      if (id === later) return;
      if (id === (worker ? desired : session)) {
        later = null; // the user went on in the one registered
        return;
      }
      want(id); // in the background: the message never waits on AutoDoc
    },
    wanted: () => desired,
    session: () => session,
    disposed: () => disposed,
    permissionAsked,
    permissionReplied,
    turnFailed,
    turnCompleted,
    dispose: async () => {
      disposed = true;
      if (heartbeat) clearInterval(heartbeat);
      attemptAbort?.abort();
      await worker;
      // the attention running now (a heartbeat among them) ends before dispose returns, so nothing
      // says this session is alive once it has gone; those waiting their turn still run, but for
      // a heartbeat. Each run is bounded (registerMs), so this wait is too.
      await attentionRuns;
      mine.release();
    },
  };
};
