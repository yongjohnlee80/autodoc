// AutoDoc's crew plugin for OpenCode 2, the part OpenCode's server loads
// (docs/decisions/crew.md#wakers-and-the-wake-scheduler). The waker is the TUI's part (tui.js); this
// one does a single thing the TUI can't: it names the process that wakes this crew session
// ($AUTODOC_CREW_WAKER) in every shell the agent starts, so an opencode the agent runs there finds
// the session already has its waker and does nothing (crew.js): one plugin per session wakes it.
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

// server names pid, the session's waker, in the environment of every shell this server starts.
export const server = async (ctx, pid = waker()) => {
  if (!pid) return;
  await ctx.shell.hook("create.before", (event) => {
    event.env.AUTODOC_CREW_WAKER = String(pid);
  });
};

export default Plugin.define({ id: "autodoc-crew", setup: (ctx) => server(ctx) });
