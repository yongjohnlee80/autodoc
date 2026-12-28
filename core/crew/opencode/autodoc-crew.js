// AutoDoc's crew plugin for OpenCode 1 (docs/decisions/crew.md#wakers-and-the-wake-scheduler).
// AutoDoc writes it into a folder of its own (`autodoc crew plugin --opencode`), as that folder's
// index.js, and its host loads the folder through $OPENCODE_CONFIG_CONTENT; it writes nothing into
// the project. OpenCode 1 imports the folder's index.js; OpenCode 2 loads the folder's tui.js and
// server.js instead, and never this file. The waker itself is crew.js, which this file gives
// OpenCode 1's side: its client's routes, its events, and a session of its own made at load, since a
// fresh opencode, one not started to resume a session, has none until its first message: the plugin
// makes one, shows it in the TUI and registers it, and the agent is reachable before anyone types.
import { readFileSync } from "node:fs";
import { cliModel, resumed, startCrew } from "./crew.js";

// cliArgv is the command line opencode was started with. The plugin runs in the TUI's worker, whose
// process.argv is the worker's own (["bun", "…/worker.js"]), never the agent's flags, so it reads the
// process's: /proc/self/cmdline (the worker is a thread of it), else `ps`, else process.argv.
export const cliArgv = () => {
  try {
    const a = readFileSync("/proc/self/cmdline", "utf8").split("\0").filter(Boolean);
    if (a.length) return a;
  } catch {}
  try {
    const out = Bun.spawnSync(["ps", "-o", "args=", "-p", String(process.pid)]).stdout.toString().trim();
    if (out) return out.split(/\s+/);
  } catch {}
  return process.argv;
};

// SHOW_AT are the waits before each ask that the TUI show the session made at load: the TUI may not
// listen yet when the plugin loads, and an ask it misses is lost.
const SHOW_AT = [0, 500, 1000, 2000, 4000];

export const AutodocCrew = async ({ client }, options = {}) => {
  let model = null; // the model opencode was started with, which a wake's prompt names
  // show asks opencode's TUI to show session id: POST /tui/select-session on the plugin's own client,
  // the TUI's server being reachable only through it (this client has no method for the route).
  // Without the route the session is still woken; it shows once the user opens it.
  const show = (id) => {
    const http = client._client;
    if (typeof http?.post !== "function") return Promise.resolve(false);
    return Promise.resolve()
      .then(() => http.post({ url: "/tui/select-session", body: { sessionID: id }, headers: { "content-type": "application/json" } }))
      .then((r) => !r?.error && r?.data === true, () => false);
  };
  const crew = startCrew(
    {
      log: (level, message) => client.app.log({ body: { service: "autodoc-crew", level, message } }),
      info: async (id, signal) => (await client.session.get({ path: { id }, signal }))?.data ?? null,
      // promptAsync: a busy session takes the turn in at its next step
      prompt: async (id, text) => {
        const r = await client.session.promptAsync({ path: { id }, body: { parts: [{ type: "text", text }], ...(model ? { model } : {}) } });
        return !r.error;
      },
      show,
    },
    options,
  );
  if (!crew) return {};
  const argv = options.argv ?? cliArgv();
  model = cliModel(argv);
  // prepare makes the agent reachable before anyone types: a fresh opencode has no session until its
  // first message, so the plugin makes one, wants it registered, and asks the TUI to show it, so the
  // user's own first message lands in it too and no empty session is left. A session the agent chats
  // in first is its own: the one made is then left alone.
  const prepare = async () => {
    try {
      const made = await client.session.create({ body: {} });
      const id = made?.data?.id;
      if (!id) {
        crew.log("warn", "making a session at load failed: AutoDoc can wake this agent once it has a message");
        return;
      }
      if (crew.disposed() || crew.wanted()) return;
      crew.want(id);
      for (const ms of SHOW_AT) {
        await Bun.sleep(ms);
        if (crew.disposed() || crew.wanted() !== id) return;
        await show(id);
      }
    } catch (e) {
      crew.log("warn", `making a session at load failed: ${String(e).slice(0, 300)}`);
    }
  };
  if (options.prepare !== false && !resumed(argv)) prepare();
  return {
    "chat.message": async (input) => {
      crew.chat(input.sessionID);
    },
    event: async ({ event }) => {
      const p = event?.properties ?? {};
      if (event?.type === "permission.asked") {
        crew.permissionAsked(p.id, [p.permission, (p.patterns ?? []).join(" ")].filter(Boolean).join(": "));
      } else if (event?.type === "permission.replied") {
        crew.permissionReplied(p.requestID);
      } else if (event?.type === "session.error") {
        const e = p.error ?? {};
        // a turn the user stopped (MessageAbortedError) is no failure of the model's
        crew.turnFailed(p.sessionID, e.data?.message ?? e.message ?? e.name, e.name === "MessageAbortedError");
      } else if (event?.type === "message.updated") {
        const info = p.info ?? {};
        if (info.role === "assistant" && info.time?.completed && !info.error) crew.turnCompleted(info.sessionID);
      }
    },
    "shell.env": async (_input, output) => {
      output.env.AUTODOC_CREW_WAKER = String(process.pid);
    },
    dispose: () => crew.dispose(),
  };
};
