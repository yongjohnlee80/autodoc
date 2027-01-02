// AutoDoc's crew plugin for OpenCode 2, the part OpenCode's TUI loads
// (docs/decisions/crew.md#wakers-and-the-wake-scheduler). The waker is crew.js; this file gives it
// OpenCode 2's side, and it runs in the TUI for three reasons, each read on OpenCode 2.5.1:
//   - the TUI is the agent's own process, started with the agent's environment and command line. The
//     server is not always: a plain `opencode` attaches to one background server for the user;
//   - OpenCode unloads a server plugin once its folder has had no session activity for a while (an
//     hour by default), which is when an agent waits for mail. A TUI part stays for the TUI's life;
//   - only the TUI can show a session, and a turn started in one it does not show is one the user
//     never sees.
// A fresh opencode, one not started to resume a session, has no session until its first message, so
// the plugin makes one, on the model and agent the TUI was started with, shows it and registers it:
// the agent is reachable before anyone types. One started on a session (--continue, --session) has
// that one registered at load.
// A wake goes to the session on the screen when it is the agent's own, so the screen stays where the
// user has it; else to the one the agent last chatted in, the one registered. Which are its own is
// said by a mark the plugin puts in a session's metadata when it registers one (MARK): agents in one
// folder see each other's sessions in OpenCode's list, and a wake must not start a turn in another's.
import { Plugin } from "@opencode/plugin/tui";
import { cliAgent, cliModel, resumed, startCrew } from "./crew.js";

// ROUTE_AT are the waits before each look at the session the TUI shows, for an opencode started on
// one: it may show it a moment after its plugins load.
const ROUTE_AT = [0, 100, 250, 500, 1000, 2000];

// MODEL_AT are the waits before each ask for the model the TUI is on, which it knows a moment after
// its plugins load. Past them, the model its command line names is used, else the server's default.
const MODEL_AT = [0, 100, 250, 500, 1000, 1500];

// MARK is the key of AutoDoc's mark in a session's metadata: { agent, session }, the crew agent that
// first registered it and the session's own id. A fork takes its source's metadata along, so a mark
// that names another session is none.
const MARK = "autodoc.crew";
const marked = (info) => {
  const m = info?.metadata?.[MARK];
  return m?.agent && m.session === info.id ? m.agent : null;
};

// whoami is the crew agent this process runs as, the same over its restarts, as `autodoc crew whoami`
// says it; null when it says none within ms.
const whoami = async (ms) => {
  let p;
  try {
    p = Bun.spawn(["autodoc", "crew", "whoami"], { env: process.env, stdin: "ignore", stdout: "pipe", stderr: "ignore" });
  } catch {
    return null;
  }
  const timer = setTimeout(() => p.kill(), ms);
  try {
    const { store, profile } = JSON.parse(await new Response(p.stdout).text());
    return store && profile ? `${store}/${profile}` : null;
  } catch {
    return null;
  } finally {
    clearTimeout(timer);
  }
};

// WHOAMI_MS bounds one run of it.
const WHOAMI_MS = 5000;

// tui starts the waker in OpenCode 2's TUI, whose plugin context is context, and answers what stops
// it; undefined where it does nothing (crew.js: outside a crew session, or under the session's own
// opencode).
export const tui = (context, options = {}) => {
  const argv = options.argv ?? process.argv; // the TUI's own, so the agent's flags
  const routeAt = options.routeAt ?? ROUTE_AT;
  const modelAt = options.modelAt ?? MODEL_AT;
  const client = context.client;
  // route is the screen the TUI is on, under any dialog; null when it doesn't say.
  const route = () => {
    try {
      return context.ui.router.current() ?? null;
    } catch {
      return null;
    }
  };
  // shown is the session the TUI shows, or null on any other screen.
  const shown = () => {
    const r = route();
    return r?.type === "session" && r.sessionID ? r.sessionID : null;
  };
  // show has the TUI show session id; it changes nothing when that is the one showing.
  const show = (id) => {
    if (shown() === id) return true;
    try {
      context.ui.router.navigate({ type: "session", sessionID: id });
      return true;
    } catch {
      return false;
    }
  };
  const get = async (id) => (await client.session.get({ sessionID: id })) ?? null;
  // agent is who this agent is (whoami), asked until it is known.
  let known = null;
  const agent = async () => (known ??= await whoami(WHOAMI_MS));
  const registered = new Set(); // the sessions this plugin registered, for one that bears no mark
  // mark says in session id's metadata that it is this agent's, unless it is marked already: the agent
  // that had it first keeps it. An update replaces the metadata whole, so what is there goes along. An
  // OpenCode that can't is left as it is: registered knows the session for as long as this TUI runs.
  const mark = async (id) => {
    registered.add(id);
    const me = await agent();
    const info = me && (await get(id));
    if (!info || marked(info)) return;
    await client.session.update({ sessionID: id, metadata: { ...info.metadata, [MARK]: { agent: me, session: id } } });
  };
  // unused is the session being made for the home screen, or one made that no wake took. Wakes that
  // come together share it, and one made too late for its wake is there for the next, unless the user
  // has chatted in it (registered) or deleted it since.
  let unused = null; // { made: a promise of its id, id }
  const forHome = async (signal) => {
    if (unused?.id && !(await get(unused.id).catch(() => null))) unused = null;
    const its = (unused ??= {});
    its.made ??= make().then((id) => {
      its.id = id;
      if (id) mark(id).catch(() => {}); // not registered yet, and the next wake may come before it is
      return id;
    });
    let id = null;
    try {
      id = await its.made;
      return id;
    } finally {
      if (unused === its && !(id && signal?.aborted)) unused = null;
    }
  };
  // target is the session a wake for session id goes to:
  //   - the one on the screen when it is the agent's own (a subagent's counts as its agent's);
  //   - on the home screen, which the user's /new leads to, a new one: it is what they asked for, and
  //     has no session before its first message. What they typed there stays there, unsent;
  //   - else id: another agent's on the screen, one nobody marked, or a screen that is no session.
  const target = async (id, signal) => {
    const r = route();
    if (r?.type === "home") return (await forHome(signal)) ?? id;
    if (r?.type !== "session" || r.sessionID === id) return id;
    let info = await get(r.sessionID);
    while (info?.parentID) info = await get(info.parentID);
    if (!info) return id;
    const owner = marked(info);
    return (owner ? owner === (await agent()) : registered.has(info.id)) ? info.id : id;
  };
  const crew = startCrew(
    {
      // the TUI has no log of its own for a plugin: what the user must know is shown, briefly
      log: (level, message) => {
        context.ui.toast.show({ variant: level === "error" ? "error" : "warning", title: "AutoDoc crew", message });
      },
      info: get,
      // prompt: its default delivery steers, so a busy session takes the turn in at its next step
      prompt: async (id, text) => {
        await client.session.prompt({ sessionID: id, text });
        return true;
      },
      show,
      target,
      registered: (id) => {
        if (id === unused?.id) unused = null;
        return mark(id);
      },
    },
    options,
  );
  if (!crew) return undefined;
  const stops = [];
  const on = (type, handle) => {
    stops.push(
      context.data.on(type, (event) => {
        try {
          handle(event?.data ?? {});
        } catch {}
      }),
    );
  };
  // a message of the user's (or a wake's own) in a session is the agent chatting in it; a subagent's
  // session is told from the agent's when it is registered (crew.js)
  on("session.inbox.enqueued", (d) => {
    if (d.item?.type === "user") crew.chat(d.sessionID);
  });
  on("permission.asked", (d) => crew.permissionAsked(d.id, [d.action, (d.resources ?? []).join(" ")].filter(Boolean).join(": ")));
  on("permission.replied", (d) => crew.permissionReplied(d.requestID));
  on("session.execution.failed", (d) => crew.turnFailed(d.sessionID, d.error?.message ?? d.error?.type));
  on("session.execution.interrupted", (d) => crew.turnFailed(d.sessionID, null, true)); // the user stopped it
  on("session.execution.succeeded", (d) => crew.turnCompleted(d.sessionID));
  // make makes a session and answers its id, null for none. It starts on the TUI's model once it
  // knows it, looked for at each of waits, else on the one its command line names; and on the agent
  // its command line names. Without them it would run on the server's defaults, which may not be what
  // the agent was started on. It makes none once stop says so.
  const make = async (waits = [0], stop = () => false) => {
    let model = null;
    for (const ms of waits) {
      await Bun.sleep(ms);
      if (stop()) return null;
      try {
        const m = context.ui.model.current();
        if (m?.providerID && m?.modelID) {
          model = { providerID: m.providerID, id: m.modelID };
          break;
        }
      } catch {}
    }
    const named = model ? null : cliModel(argv);
    if (named) model = { providerID: named.providerID, id: named.modelID };
    const runs = cliAgent(argv);
    const made = await client.session.create({
      location: context.location ?? context.data.location.default(),
      ...(model ? { model } : {}),
      ...(runs ? { agent: runs } : {}),
    });
    return made?.id ?? null;
  };
  // prepare makes the agent reachable before anyone types. An opencode started on a session shows
  // it: that one is registered. A fresh one shows none, so the plugin makes one, wants it registered
  // and has the TUI show it, so the user's own first message lands in it too. A session the agent
  // chats in first is its own: the one made is then left alone, and the TUI is not moved from it.
  const prepare = async () => {
    try {
      const onASession = resumed(argv);
      for (const ms of onASession ? routeAt : routeAt.slice(0, 1)) {
        await Bun.sleep(ms);
        if (crew.disposed() || crew.wanted()) return;
        const id = shown();
        if (id) return crew.want(id);
      }
      if (onASession) return; // it shows none yet: its own is registered at its first message
      const chatted = () => crew.disposed() || Boolean(crew.wanted());
      const id = await make(modelAt, chatted);
      if (chatted()) return;
      if (!id) {
        crew.log("warn", "making a session at load failed: AutoDoc can wake this agent once it has a message");
        return;
      }
      crew.want(id);
      if (!shown()) show(id);
    } catch (e) {
      crew.log("warn", `making a session at load failed: ${String(e).slice(0, 300)}`);
    }
  };
  if (options.prepare !== false) prepare();
  return () => {
    for (const stop of stops) {
      try {
        stop();
      } catch {}
    }
    return crew.dispose();
  };
};

export default Plugin.define({ id: "autodoc-crew", setup: (context) => tui(context) });
