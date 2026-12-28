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
// that one registered at load. After that, the session the agent last chatted in is the one woken.
import { Plugin } from "@opencode/plugin/tui";
import { cliAgent, cliModel, resumed, startCrew } from "./crew.js";

// ROUTE_AT are the waits before each look at the session the TUI shows, for an opencode started on
// one: it may show it a moment after its plugins load.
const ROUTE_AT = [0, 100, 250, 500, 1000, 2000];

// MODEL_AT are the waits before each ask for the model the TUI is on, which it knows a moment after
// its plugins load. Past them, the model its command line names is used, else the server's default.
const MODEL_AT = [0, 100, 250, 500, 1000, 1500];

// tui starts the waker in OpenCode 2's TUI, whose plugin context is context, and answers what stops
// it; undefined where it does nothing (crew.js: outside a crew session, or under the session's own
// opencode).
export const tui = (context, options = {}) => {
  const argv = options.argv ?? process.argv; // the TUI's own, so the agent's flags
  const routeAt = options.routeAt ?? ROUTE_AT;
  const modelAt = options.modelAt ?? MODEL_AT;
  const client = context.client;
  // shown is the session the TUI shows, or null on any other screen.
  const shown = () => {
    try {
      const r = context.ui.router.current();
      return r?.type === "session" && r.sessionID ? r.sessionID : null;
    } catch {
      return null;
    }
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
  const crew = startCrew(
    {
      // the TUI has no log of its own for a plugin: what the user must know is shown, briefly
      log: (level, message) => {
        context.ui.toast.show({ variant: level === "error" ? "error" : "warning", title: "AutoDoc crew", message });
      },
      info: async (id) => (await client.session.get({ sessionID: id })) ?? null,
      // prompt: its default delivery steers, so a busy session takes the turn in at its next step
      prompt: async (id, text) => {
        await client.session.prompt({ sessionID: id, text });
        return true;
      },
      show,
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
  // started is the model and agent a session the plugin makes starts on: the TUI's model once it
  // knows it, else the one its command line names; the agent its command line names. Without them
  // the session would run on the server's defaults, which may not be what the agent was started on.
  const started = async () => {
    let model = null;
    for (const ms of modelAt) {
      await Bun.sleep(ms);
      if (crew.disposed() || crew.wanted()) return null;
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
    const agent = cliAgent(argv);
    return { ...(model ? { model } : {}), ...(agent ? { agent } : {}) };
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
      const start = await started();
      if (!start || crew.disposed() || crew.wanted()) return;
      const made = await client.session.create({ location: context.location ?? context.data.location.default(), ...start });
      const id = made?.id;
      if (!id) {
        crew.log("warn", "making a session at load failed: AutoDoc can wake this agent once it has a message");
        return;
      }
      if (crew.disposed() || crew.wanted()) return;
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
