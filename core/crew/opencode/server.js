// AutoDoc's crew plugin for OpenCode 2, the part OpenCode's server loads
// (docs/decisions/crew.md#wakers-and-the-wake-scheduler). The waker is the TUI's part (tui.js); this
// one does what the TUI can't, in the environment of every shell the agent starts:
//   - it names the process that wakes this crew session ($AUTODOC_CREW_WAKER), so an opencode the
//     agent runs there finds the session already has its waker and does nothing (crew.js): one
//     plugin per session wakes it;
//   - it gives $OPENCODE_CONFIG_CONTENT back the value it had before AutoDoc's setup. Many an
//     opencode command (`opencode models` is one) starts the user's shared background server and
//     leaves it running with the environment it was given: with the agent's own value, every plain
//     opencode of the user's would have AutoDoc's MCP server there, and act as this agent.
import { Plugin } from "@opencode/plugin";
import { alive } from "./crew.js";

// waker is the process that wakes this server's crew session, or null when no one process does:
//   - one an opencode above this one already named, still alive: this server runs under it;
//   - else this server's own TUI, where the server is that TUI's private one: `opencode
//     --standalone` starts it as its child, as `serve --stdio`;
//   - else none: a server other clients share, whose shells are not one agent's, or no crew session.
export const waker = (env = process.env, argv = process.argv, ppid = process.ppid) => {
  if (!env.AUTODOC_CREW_CONTEXT) return null;
  const holder = Number(env.AUTODOC_CREW_WAKER);
  if (holder && alive(holder)) return holder;
  return argv.includes("--stdio") && ppid > 1 ? ppid : null;
};

// before is what $OPENCODE_CONFIG_CONTENT was before AutoDoc's setup, null for unset, as the setup
// says it ("unset", or "set:" and the value); undefined where the shells are not to be changed: a
// server other clients share, whose shells have their client's environment, no crew session, or a
// setup that didn't say.
export const before = (env = process.env, argv = process.argv) => {
  if (!env.AUTODOC_CREW_CONTEXT || !argv.includes("--stdio")) return undefined;
  const said = env.AUTODOC_OPENCODE_CONFIG_BEFORE;
  if (said === "unset") return null;
  return said?.startsWith("set:") ? said.slice("set:".length) : undefined;
};

// server puts pid, the session's waker, and config, OpenCode's settings as they were (before), in the
// environment of every shell this server starts.
export const server = async (ctx, pid = waker(), config = before()) => {
  if (!pid && config === undefined) return;
  await ctx.shell.hook("create.before", (event) => {
    if (pid) event.env.AUTODOC_CREW_WAKER = String(pid);
    if (config === undefined) return;
    if (config === null) delete event.env.OPENCODE_CONFIG_CONTENT;
    else event.env.OPENCODE_CONFIG_CONTENT = config;
  });
};

export default Plugin.define({ id: "autodoc-crew", setup: (ctx) => server(ctx) });
