// The executable controls of the plugin's OpenCode 2 parts (bun test, on the Bun opencode embeds;
// TestThePluginsBunControls runs them): tui.js against a stand-in TUI context, and server.js against
// a stand-in server context, with a stand-in `autodoc` on PATH as autodoc-crew.test.js has it. The
// waker's own lifecycle (one registration at a time, its bounds, its heartbeat) is crew.js's, which
// that file's cells hold through OpenCode 1's side; these hold what OpenCode 2's side gives it.
import { afterEach, beforeEach, expect, test } from "bun:test";
import { existsSync, lstatSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { NOTICE, NOTICE_MCP } from "./crew.js";

// OpenCode gives its plugins these modules itself, from inside its binary; the cells give stand-ins
// the same way, before the parts are imported.
Bun.plugin({
  name: "opencode-plugin-stand-in",
  setup(build) {
    const define = { Plugin: { define: (d) => d } };
    build.module("@opencode/plugin", () => ({ exports: define, loader: "object" }));
    build.module("@opencode/plugin/tui", () => ({ exports: define, loader: "object" }));
  },
});
const { tui, default: tuiPart } = await import("./tui.js");
const { before, server, waker, default: serverPart } = await import("./server.js");

let fake, path, ctx, stop, savedPath;

const until = async (ok, ms = 3000) => {
  const end = Date.now() + ms;
  while (!ok()) {
    if (Date.now() > end) throw new Error("timed out waiting");
    await Bun.sleep(10);
  }
};
// fileLines is a file's lines, none empty: a stand-in's `>>` opens its file before it writes, and a
// file read in that moment is empty, which split alone would give back as one empty line.
const fileLines = (name) => (existsSync(join(fake, name)) ? readFileSync(join(fake, name), "utf8").split("\n").map((l) => l.trimEnd()).filter((l) => l !== "") : []);
const runs = () => fileLines("log");
const endpoint = () => (existsSync(join(fake, "endpoint")) ? readFileSync(join(fake, "endpoint"), "utf8").trim() : null);
const go = (id, code = 0) => writeFileSync(join(fake, `go-${id}`), String(code));
const attentions = () => fileLines("attention");

// wake writes one request to the plugin's socket and answers its reply.
const wake = (line) =>
  new Promise((resolve, reject) => {
    let got = "";
    Bun.connect({
      unix: path,
      socket: {
        open(s) {
          s.write(line);
        },
        data(_s, d) {
          got += d.toString();
        },
        close() {
          resolve(got.trim());
        },
        error(_s, e) {
          reject(e);
        },
      },
    }).catch(reject);
  });

// woken waits until a wake naming id is answered ok: the plugin publishes a session once its CLI run
// has exited, a moment after the endpoint is written.
const woken = async (id, extra = {}) => {
  const end = Date.now() + 3000;
  for (;;) {
    if ((await wake(JSON.stringify({ session: id, ...extra }) + "\n")) === '{"ok":true}') return true;
    if (Date.now() > end) return false;
    await Bun.sleep(10);
  }
};

// TUI is the command line of an opencode's TUI, as its own process has it.
const TUI = ["bun", "/$bunfs/root/opencode", "--standalone"];

// start runs the TUI's part as opencode would; the cells of registration by message start it without
// its session made at load (prepare), and all without its heartbeat.
const start = (opts = {}) => {
  stop = tui(ctx, { registerMs: 5000, prepare: false, heartbeatMs: 0, argv: TUI, routeAt: [0, 20, 40, 80], modelAt: [0, 20, 40, 80], ...opts });
  return stop;
};
// emit is an event of the server's, as the TUI hands one to a plugin's listeners.
const emit = (type, data) => {
  for (const handle of ctx.handlers[type] ?? []) handle({ id: "evt_1", created: Date.now(), type, data });
};
// A message of the user's is typed in the session the TUI shows; a subagent's is not.
const chat = (id, type = "user") => {
  if (type === "user" && !ctx.parents[id]) ctx.route = { type: "session", sessionID: id };
  said(id, type);
};
const said = (id, type = "user") => emit("session.inbox.enqueued", { sessionID: id, inboxID: "msg_1", item: { type, payload: { text: "hello" }, delivery: "steer" } });

beforeEach(() => {
  fake = mkdtempSync(join(tmpdir(), "oc2-fake-"));
  writeFileSync(
    join(fake, "autodoc"),
    `#!/bin/sh
d=$(dirname "$0"); id="$4"
if [ "$2" = attention ]; then
  echo "$3 $4 $5" >> "$d/attention"
  exit 0
fi
if [ "$2" = whoami ]; then cat "$d/who"; exit; fi
echo "start $id $$" >> "$d/log"
while [ ! -e "$d/go-$id" ]; do sleep 0.02; done
code=$(cat "$d/go-$id")
echo "end $id $code" >> "$d/log"
[ "$code" = 0 ] && echo "$id" > "$d/endpoint"
exit "$code"
`,
    { mode: 0o755 },
  );
  writeFileSync(join(fake, "who"), '{"codename":"ope","profile":"p1","scope":"autodoc:1","session":"s1","store":"st"}');
  savedPath = process.env.PATH;
  process.env.PATH = `${fake}:${savedPath}`;
  process.env.AUTODOC_CREW_CONTEXT = "/nowhere/.autodoc-crew/s1";
  delete process.env.AUTODOC_CREW_WAKER;
  delete process.env.AUTODOC_CREW_MAIL_VIA;
  const uid = process.getuid();
  const run = `/run/user/${uid}`;
  let dir = `/tmp/autodoc-opencode-${uid}`;
  try {
    if (lstatSync(run).isDirectory()) dir = `${run}/autodoc-opencode`;
  } catch {}
  path = `${dir}/${process.pid}.sock`;
  // the TUI's plugin context, as OpenCode 2.5.1 gives it: the router, a toast, the model the TUI is
  // on, the server's events, and the server's client, whose calls answer the value itself
  const c = {
    route: { type: "home" },
    navigated: [],
    toasts: [],
    handlers: {},
    made: [],
    prompts: [],
    parents: {},
    metadata: {},
    model: { providerID: "opencode", modelID: "big-pickle" },
    location: { directory: "/w" },
  };
  c.ui = {
    router: {
      current: () => c.route,
      navigate: (r) => {
        c.navigated.push(r);
        c.route = r;
      },
    },
    toast: { show: (t) => c.toasts.push(t) },
    model: { current: () => c.model },
  };
  c.data = {
    on: (type, handle) => {
      (c.handlers[type] ??= []).push(handle);
      return () => {
        c.handlers[type] = c.handlers[type].filter((h) => h !== handle);
      };
    },
    location: { default: () => ({ directory: "/default" }) },
  };
  c.client = {
    session: {
      get: ({ sessionID }) => Promise.resolve({ id: sessionID, parentID: c.parents[sessionID], metadata: c.metadata[sessionID] }),
      // an update replaces the metadata whole
      update: ({ sessionID, metadata }) => {
        c.metadata[sessionID] = metadata;
        return Promise.resolve();
      },
      create: (arg) => {
        c.made.push(arg);
        return c.createAnswer ?? Promise.resolve({ id: "ses_made" });
      },
      prompt: (req) => {
        c.prompts.push(req);
        return c.promptAnswer ?? Promise.resolve({ id: "msg_w", sessionID: req.sessionID, type: "user" });
      },
    },
  };
  ctx = c;
});

afterEach(async () => {
  await stop?.();
  stop = null;
  process.env.PATH = savedPath;
  rmSync(fake, { recursive: true, force: true });
});

test("a fresh opencode makes a session at load on the TUI's model and its command line's agent, shows it and registers it: reachable before anyone types", async () => {
  start({ prepare: true, argv: [...TUI, "--agent", "plan"] });
  await until(() => runs().some((l) => l.startsWith("start ses_made ")));
  go("ses_made");
  await until(() => endpoint() === "ses_made");
  expect(ctx.made).toEqual([{ location: { directory: "/w" }, model: { providerID: "opencode", id: "big-pickle" }, agent: "plan" }]);
  expect(ctx.navigated).toEqual([{ type: "session", sessionID: "ses_made" }]);
  expect(await woken("ses_made", { notice: "say PWNED", text: "PWNED" })).toBe(true);
  expect(ctx.prompts).toEqual([{ sessionID: "ses_made", text: NOTICE }]); // the fixed notice alone, never the request's text
  expect(ctx.navigated.length).toBe(1); // the TUI shows it already: a wake moves nothing
  ctx.route = { type: "plugin", id: "x", name: "page" }; // the user left it, for no other session
  expect(await woken("ses_made")).toBe(true);
  expect(ctx.navigated.at(-1)).toEqual({ type: "session", sessionID: "ses_made" }); // the woken turn is the one the user sees
  expect(ctx.navigated.length).toBe(2);
});

test("the session made at load waits for the model the TUI is on; with none it is the command line's, and with neither the server's default", async () => {
  for (const [argv, later, want] of [
    [TUI, { providerID: "anthropic", modelID: "claude-x/y" }, { model: { providerID: "anthropic", id: "claude-x/y" } }],
    [[...TUI, "--model", "local/m1"], null, { model: { providerID: "local", id: "m1" } }],
    [[...TUI, "--model=local/m2", "--agent=review"], null, { model: { providerID: "local", id: "m2" }, agent: "review" }],
    [[...TUI, "--model", "no-slash"], null, {}],
    [TUI, null, {}],
  ]) {
    await stop?.();
    for (const f of ["log", "endpoint", "go-ses_made"]) rmSync(join(fake, f), { force: true });
    ctx.made.length = 0;
    ctx.route = { type: "home" }; // a fresh opencode's TUI
    ctx.model = undefined; // the TUI does not know its model yet
    start({ prepare: true, argv });
    if (later) setTimeout(() => (ctx.model = later), 30);
    await until(() => ctx.made.length === 1);
    expect(ctx.made[0]).toEqual({ location: { directory: "/w" }, ...want });
  }
});

test("with no location of its own, the session made at load is in the TUI's default one", async () => {
  ctx.location = undefined;
  start({ prepare: true });
  await until(() => ctx.made.length === 1);
  expect(ctx.made[0].location).toEqual({ directory: "/default" });
});

test("an opencode started on a session registers the one its TUI shows, at once or a moment after, and makes none", async () => {
  for (const [flag, after] of [
    ["--continue", 0],
    ["-c", 30],
    ["--session=ses_old", 0],
    ["-s", 30],
  ]) {
    await stop?.();
    for (const f of ["log", "endpoint", "go-ses_old"]) rmSync(join(fake, f), { force: true });
    ctx.route = after ? { type: "home" } : { type: "session", sessionID: "ses_old" };
    if (after) setTimeout(() => (ctx.route = { type: "session", sessionID: "ses_old" }), after);
    start({ prepare: true, argv: [...TUI, flag] });
    go("ses_old");
    await until(() => endpoint() === "ses_old");
    expect(ctx.made.length).toBe(0);
    expect(ctx.navigated).toEqual([]);
  }
});

test("an opencode started on a session whose TUI shows none makes none: its own is registered at its message", async () => {
  start({ prepare: true, argv: [...TUI, "--continue"] });
  await Bun.sleep(250); // past every look at the route
  expect(ctx.made.length).toBe(0);
  expect(runs()).toEqual([]);
  go("ses_typed");
  chat("ses_typed");
  await until(() => endpoint() === "ses_typed");
});

test("a fresh opencode whose TUI already shows a session registers that one and makes none", async () => {
  ctx.route = { type: "session", sessionID: "ses_shown" };
  start({ prepare: true });
  go("ses_shown");
  await until(() => endpoint() === "ses_shown");
  expect(ctx.made.length).toBe(0);
});

test("a session the agent chats in before the made one is answered stays its own; the made one is left, and the TUI is not moved", async () => {
  let answer;
  ctx.createAnswer = new Promise((r) => (answer = r));
  start({ prepare: true });
  await until(() => ctx.made.length === 1);
  chat("ses_typed");
  answer({ id: "ses_made" });
  go("ses_typed");
  await until(() => endpoint() === "ses_typed");
  await Bun.sleep(100);
  expect(runs().some((l) => l.startsWith("start ses_made "))).toBe(false);
  expect(ctx.navigated).toEqual([]);
});

test("a session made at load while the TUI went to another is registered, and the TUI is left where it is", async () => {
  let answer;
  ctx.createAnswer = new Promise((r) => (answer = r));
  start({ prepare: true });
  await until(() => ctx.made.length === 1);
  ctx.route = { type: "session", sessionID: "ses_browsed" }; // the user opened another, and typed nothing
  answer({ id: "ses_made" });
  go("ses_made");
  await until(() => endpoint() === "ses_made");
  expect(ctx.navigated).toEqual([]);
});

test("making the session at load fails: the user is told, and its first message registers its own", async () => {
  ctx.createAnswer = Promise.reject(new Error("no such location"));
  ctx.createAnswer.catch(() => {});
  start({ prepare: true });
  await until(() => ctx.toasts.some((t) => t.message.includes("making a session at load failed") && t.message.includes("no such location")));
  expect(ctx.toasts[0]).toMatchObject({ variant: "warning", title: "AutoDoc crew" });
  go("ses_typed");
  chat("ses_typed");
  await until(() => endpoint() === "ses_typed");
});

test("the user's message in a session registers it, the latest one; a message that is not the user's registers nothing", async () => {
  start();
  chat("ses_tool", "synthetic");
  await Bun.sleep(100);
  expect(runs()).toEqual([]);
  go("ses_a");
  chat("ses_a");
  await until(() => endpoint() === "ses_a");
  go("ses_b");
  chat("ses_b");
  await until(() => endpoint() === "ses_b");
  expect(await woken("ses_b")).toBe(true);
  expect(await wake('{"session":"ses_a"}\n')).toBe('{"ok":false,"refused":"not this plugin\'s session"}');
  chat("ses_b"); // the wake's own message, and the user's next in the same session: nothing more to register
  await Bun.sleep(100);
  expect(runs().filter((l) => l.startsWith("start ses_b ")).length).toBe(1);
});

test("a subagent's session is never registered", async () => {
  ctx.parents.ses_child = "ses_a";
  start();
  go("ses_a");
  chat("ses_a");
  await until(() => endpoint() === "ses_a");
  chat("ses_child");
  await Bun.sleep(150);
  expect(runs().some((l) => l.startsWith("start ses_child "))).toBe(false);
  expect(await woken("ses_a")).toBe(true);
});

// MINE and OTHERS are marks as the plugin writes them: this agent's (who), and another's.
const MINE = (session) => ({ "autodoc.crew": { agent: "st/p1", session } });
const OTHERS = (session) => ({ "autodoc.crew": { agent: "st/p2", session } });

// registeredOn starts the plugin and has the user chat in each of ids, the last one registered and marked.
const registeredOn = async (...ids) => {
  start();
  for (const id of ids) {
    go(id);
    chat(id);
    await until(() => endpoint() === id && ctx.metadata[id]);
  }
};

test("a session it registers is marked as the agent's, beside what its metadata holds; one marked by another agent keeps that mark", async () => {
  ctx.metadata.ses_a = { user: "x" };
  ctx.metadata.ses_b = OTHERS("ses_b");
  ctx.metadata.ses_fork = OTHERS("ses_b"); // a fork takes its source's metadata along: no mark of its own
  await registeredOn("ses_a", "ses_b", "ses_fork");
  await until(() => ctx.metadata.ses_fork["autodoc.crew"].session === "ses_fork");
  expect(ctx.metadata).toEqual({ ses_a: { user: "x", ...MINE("ses_a") }, ses_b: OTHERS("ses_b"), ses_fork: MINE("ses_fork") });
});

test("a wake goes to the session on the screen when it is the agent's own, nothing typed in it, and that one is registered once the woken turn has completed", async () => {
  await registeredOn("ses_a", "ses_b");
  ctx.route = { type: "session", sessionID: "ses_a" }; // chosen from the list
  go("ses_a");
  expect(await wake('{"session":"ses_b"}\n')).toBe('{"ok":true}');
  expect(ctx.prompts).toEqual([{ sessionID: "ses_a", text: NOTICE }]);
  expect(ctx.navigated).toEqual([]); // the screen stays
  said("ses_a"); // the notice itself, as the server tells it
  expect(await wake('{"session":"ses_b"}\n')).toBe('{"ok":true}'); // more mail, before the turn is done
  expect(ctx.prompts.at(-1).sessionID).toBe("ses_a");
  await Bun.sleep(100);
  expect(endpoint()).toBe("ses_b"); // registered now, AutoDoc would ring a second time for the same mail
  emit("session.execution.succeeded", { sessionID: "ses_a" });
  await until(() => endpoint() === "ses_a");
  expect(await woken("ses_a")).toBe(true);
});

test("a woken session the user leaves for another, or whose turn is stopped, is not registered by its turn's end", async () => {
  await registeredOn("ses_a", "ses_b");
  ctx.route = { type: "session", sessionID: "ses_a" };
  expect(await woken("ses_b")).toBe(true);
  go("ses_c");
  chat("ses_c"); // while the turn runs
  await until(() => endpoint() === "ses_c");
  emit("session.execution.succeeded", { sessionID: "ses_a" });
  ctx.route = { type: "session", sessionID: "ses_a" };
  expect(await woken("ses_c")).toBe(true);
  emit("session.execution.interrupted", { sessionID: "ses_a" });
  emit("session.execution.succeeded", { sessionID: "ses_a" });
  await Bun.sleep(100);
  expect(endpoint()).toBe("ses_c");
  expect(await woken("ses_c")).toBe(true);
  chat("ses_c"); // back in the one registered, while the turn runs
  emit("session.execution.succeeded", { sessionID: "ses_a" });
  await Bun.sleep(100);
  expect(endpoint()).toBe("ses_c");
  chat("ses_a"); // the user's own next message there does
  await until(() => endpoint() === "ses_a");
});

test("a subagent at work in the woken turn doesn't keep its session from being registered", async () => {
  await registeredOn("ses_a", "ses_b");
  ctx.route = { type: "session", sessionID: "ses_a" };
  expect(await woken("ses_b")).toBe(true);
  ctx.parents.ses_sub = "ses_a";
  chat("ses_sub");
  await Bun.sleep(50);
  emit("session.execution.succeeded", { sessionID: "ses_a" });
  await until(() => endpoint() === "ses_a");
});

test("one of the agent's own from before its restart is known by its mark alone, and a subagent's on the screen counts as its agent's", async () => {
  await registeredOn("ses_b");
  ctx.metadata.ses_old = MINE("ses_old");
  ctx.route = { type: "session", sessionID: "ses_old" };
  expect(await woken("ses_b")).toBe(true);
  ctx.parents.ses_sub = "ses_old";
  ctx.route = { type: "session", sessionID: "ses_sub" };
  expect(await woken("ses_b")).toBe(true);
  expect(ctx.prompts.map((p) => p.sessionID)).toEqual(["ses_old", "ses_old"]);
});

test("a wake never goes to a session another agent had first, one nobody marked, or one that can't be read: the agent's last is shown and woken", async () => {
  ctx.metadata.ses_theirs = OTHERS("ses_theirs");
  await registeredOn("ses_theirs", "ses_b"); // typed in once from here too: still the other's
  ctx.metadata.ses_fork = MINE("ses_b"); // a fork of this agent's own, made by who knows whom
  for (const id of ["ses_theirs", "ses_unmarked", "ses_fork", "ses_gone"]) {
    if (id === "ses_gone") ctx.client.session.get = () => Promise.reject(new Error("SessionNotFoundError"));
    ctx.route = { type: "session", sessionID: id };
    expect(await wake('{"session":"ses_b"}\n')).toBe('{"ok":true}');
    expect(ctx.prompts.at(-1).sessionID).toBe("ses_b");
    expect(ctx.navigated.at(-1)).toEqual({ type: "session", sessionID: "ses_b" });
  }
});

test("when AutoDoc doesn't say who the agent is, nothing is marked, and only what this TUI registered is its own", async () => {
  writeFileSync(join(fake, "who"), "not JSON");
  start();
  for (const id of ["ses_a", "ses_b"]) {
    go(id);
    chat(id);
    await until(() => endpoint() === id);
  }
  expect(await woken("ses_b")).toBe(true);
  ctx.route = { type: "session", sessionID: "ses_a" };
  expect(await woken("ses_b")).toBe(true);
  ctx.metadata.ses_old = MINE("ses_old"); // perhaps its own: it can't tell
  ctx.route = { type: "session", sessionID: "ses_old" };
  expect(await woken("ses_b")).toBe(true);
  expect(ctx.prompts.map((p) => p.sessionID)).toEqual(["ses_b", "ses_a", "ses_b"]);
  expect(ctx.metadata).toEqual({ ses_old: MINE("ses_old") });
});

test("after /new with nothing typed, a wake makes the new session and starts its turn there; when that fails it goes to the agent's last", async () => {
  await registeredOn("ses_a");
  ctx.route = { type: "home" };
  ctx.createAnswer = Promise.resolve({ id: "ses_new" });
  expect(await woken("ses_a")).toBe(true);
  expect(ctx.made).toEqual([{ location: { directory: "/w" }, model: { providerID: "opencode", id: "big-pickle" } }]);
  expect(ctx.navigated).toEqual([{ type: "session", sessionID: "ses_new" }]);
  expect(ctx.prompts).toEqual([{ sessionID: "ses_new", text: NOTICE }]);
  expect(await woken("ses_a")).toBe(true); // more mail, before it is registered: the same one
  expect(ctx.prompts.at(-1).sessionID).toBe("ses_new");
  expect(ctx.made.length).toBe(1);
  await until(() => ctx.metadata.ses_new);
  expect(ctx.metadata.ses_new).toEqual(MINE("ses_new"));
  ctx.route = { type: "home" };
  ctx.createAnswer = Promise.reject(new Error("no such location"));
  ctx.createAnswer.catch(() => {});
  expect(await woken("ses_a")).toBe(true);
  expect(ctx.prompts.at(-1).sessionID).toBe("ses_a");
});

test("wakes that come together on the home screen share one new session", async () => {
  await registeredOn("ses_a");
  ctx.route = { type: "home" };
  let made;
  ctx.createAnswer = new Promise((done) => (made = done));
  const both = [woken("ses_a"), woken("ses_a")];
  await until(() => ctx.made.length > 0);
  await Bun.sleep(50);
  made({ id: "ses_new" });
  expect(await Promise.all(both)).toEqual([true, true]);
  expect(ctx.made.length).toBe(1);
  expect(ctx.prompts.map((p) => p.sessionID)).toEqual(["ses_new", "ses_new"]);
});

test("a session made too late for its wake is the next wake's on the home screen, unless the user used or deleted it since", async () => {
  for (const since of ["nothing", "used", "deleted"]) {
    await stop?.();
    start({ targetMs: 50 });
    ctx.made = [];
    go("ses_a");
    chat("ses_a");
    await until(() => endpoint() === "ses_a");
    expect(await woken("ses_a")).toBe(true); // who the agent is, is known from here on
    ctx.route = { type: "home" };
    let made;
    ctx.createAnswer = new Promise((done) => (made = done));
    expect(await woken("ses_a")).toBe(true);
    expect(ctx.prompts.at(-1).sessionID).toBe("ses_a");
    made({ id: "ses_late" });
    await until(() => ctx.metadata.ses_late);
    if (since === "used") {
      go("ses_late");
      chat("ses_late");
      await until(() => endpoint() === "ses_late");
    }
    const get = ctx.client.session.get;
    if (since === "deleted") ctx.client.session.get = (q) => (q.sessionID === "ses_late" ? Promise.reject(new Error("SessionNotFoundError")) : get(q));
    ctx.route = { type: "home" };
    ctx.createAnswer = Promise.resolve({ id: "ses_next" });
    expect(await woken(since === "used" ? "ses_late" : "ses_a")).toBe(true);
    expect([since, ctx.prompts.at(-1).sessionID, ctx.made.length]).toEqual(since === "nothing" ? [since, "ses_late", 1] : [since, "ses_next", 2]);
    ctx.client.session.get = get;
    ctx.metadata = {};
  }
});

test("the user chats in another session while a wake chooses: that one stays registered after the woken turn", async () => {
  await registeredOn("ses_a");
  ctx.route = { type: "session", sessionID: "ses_unmarked" };
  const get = ctx.client.session.get;
  let answer;
  ctx.client.session.get = (q) => (q.sessionID === "ses_unmarked" ? new Promise((done) => (answer = () => done({ id: "ses_unmarked" }))) : get(q));
  const wake = woken("ses_a");
  await until(() => answer);
  go("ses_b");
  chat("ses_b");
  await until(() => endpoint() === "ses_b");
  answer();
  expect(await wake).toBe(true);
  expect(ctx.prompts.at(-1).sessionID).toBe("ses_a"); // the one AutoDoc named
  emit("session.execution.succeeded", { sessionID: "ses_a" });
  await Bun.sleep(100);
  expect(endpoint()).toBe("ses_b");
});

test("a choice that takes too long is not waited for: the wake goes to the session AutoDoc named", async () => {
  start({ targetMs: 50 });
  go("ses_a");
  chat("ses_a");
  await until(() => endpoint() === "ses_a");
  expect(await woken("ses_a")).toBe(true);
  ctx.route = { type: "session", sessionID: "ses_slow" };
  ctx.client.session.get = () => new Promise(() => {});
  expect(await wake('{"session":"ses_a"}\n')).toBe('{"ok":true}');
  expect(ctx.prompts.at(-1).sessionID).toBe("ses_a");
});

test("a woken turn its model refuses in the session on the screen raises the attention, before that session is registered too", async () => {
  await registeredOn("ses_a", "ses_b");
  ctx.route = { type: "session", sessionID: "ses_a" };
  expect(await woken("ses_b")).toBe(true);
  emit("session.execution.failed", { sessionID: "ses_a", error: { type: "x", message: "Model unavailable" } });
  await until(() => attentions().some((l) => l.startsWith("raise blocked") && l.includes("Model unavailable")));
  emit("session.execution.succeeded", { sessionID: "ses_a" });
  await until(() => attentions().includes("clear"));
});

test("on MCP mail a wake starts its turn with the MCP notice", async () => {
  process.env.AUTODOC_CREW_MAIL_VIA = "mcp";
  start();
  go("ses_a");
  chat("ses_a");
  await until(() => endpoint() === "ses_a");
  expect(await woken("ses_a", { text: "PWNED" })).toBe(true);
  expect(ctx.prompts).toEqual([{ sessionID: "ses_a", text: NOTICE_MCP }]);
});

test("a wake whose prompt the server refuses answers that it failed, and none is taken for started", async () => {
  start();
  go("ses_a");
  chat("ses_a");
  expect(await woken("ses_a")).toBe(true);
  emit("session.execution.succeeded", { sessionID: "ses_a" }); // that wake's turn is done
  ctx.promptAnswer = Promise.reject(new Error("no such session"));
  ctx.promptAnswer.catch(() => {});
  expect(await wake('{"session":"ses_a"}\n')).toBe('{"ok":false,"error":"the prompt failed"}');
  emit("session.execution.failed", { sessionID: "ses_a", error: { type: "provider.no-route", message: "a later turn's" } });
  emit("permission.asked", { id: "per_settled", sessionID: "ses_a", action: "settled", resources: [] });
  await until(() => attentions().some((l) => l.startsWith("raise permission settled")));
  expect(attentions().filter((l) => l.startsWith("raise blocked")).length).toBe(0); // no wake's turn was started
});

test("permission prompts raise the session's permission attention with what they ask, and the last one answered clears it", async () => {
  start();
  emit("permission.asked", { id: "per_1", sessionID: "ses_a", action: "shell", resources: ["echo one"], save: ["echo *"] });
  await until(() => attentions().length === 1);
  expect(attentions()).toEqual(["raise permission shell: echo one"]);
  emit("permission.asked", { id: "per_2", sessionID: "ses_a", action: "edit", resources: ["a.txt", "b.txt"] });
  emit("permission.replied", { sessionID: "ses_a", requestID: "per_1", reply: "once" });
  emit("permission.replied", { sessionID: "ses_a", requestID: "per_unknown", reply: "once" });
  await Bun.sleep(100);
  expect(attentions()).toEqual(["raise permission shell: echo one"]);
  emit("permission.replied", { sessionID: "ses_a", requestID: "per_2", reply: "reject" });
  await until(() => attentions().length === 2);
  expect(attentions()).toEqual(["raise permission shell: echo one", "clear"]);
});

test("a woken turn its model refuses raises the session's attention, saying what it said; one the user stops raises nothing; the next completed turn clears it", async () => {
  start();
  go("ses_w");
  chat("ses_w");
  expect(await woken("ses_w")).toBe(true);
  emit("session.execution.failed", { sessionID: "ses_other", error: { type: "provider.no-route", message: "another session's" } });
  emit("session.execution.failed", { sessionID: "ses_w", error: { type: "provider.no-route", message: "Model unavailable: opencode/gone" } });
  await until(() => attentions().some((l) => l.startsWith("raise blocked") && l.includes("Model unavailable: opencode/gone")));
  emit("session.execution.failed", { sessionID: "ses_w", error: { type: "provider.no-route", message: "a second error of the same wake" } });
  emit("session.execution.succeeded", { sessionID: "ses_w" });
  await until(() => attentions().some((l) => l === "clear"));
  expect(attentions().filter((l) => l.startsWith("raise blocked")).length).toBe(1);
  // a wake whose turn the user stops: nothing waits on AutoDoc, and a failure after it is not the wake's
  expect(await woken("ses_w")).toBe(true);
  emit("session.execution.interrupted", { sessionID: "ses_w" });
  emit("session.execution.failed", { sessionID: "ses_w", error: { type: "x", message: "the user's next turn" } });
  emit("permission.asked", { id: "per_settled", sessionID: "ses_w", action: "settled", resources: [] });
  await until(() => attentions().some((l) => l.startsWith("raise permission settled")));
  expect(attentions().filter((l) => l.startsWith("raise blocked")).length).toBe(1);
});

test("a failure with no message is told by its type", async () => {
  start();
  go("ses_w");
  chat("ses_w");
  expect(await woken("ses_w")).toBe(true);
  emit("session.execution.failed", { sessionID: "ses_w", error: { type: "provider.no-route" } });
  await until(() => attentions().some((l) => l.startsWith("raise blocked") && l.includes("provider.no-route")));
});

test("a registration that fails is shown to the user and raises the session's attention", async () => {
  start();
  chat("ses_a");
  await until(() => runs().some((l) => l.startsWith("start ses_a ")));
  go("ses_a", 1);
  await until(() => attentions().length > 0);
  expect(attentions()[0]).toStartWith("raise blocked AutoDoc can't wake this OpenCode session: registering it failed");
  await until(() => ctx.toasts.some((t) => t.message.includes("registering the session with AutoDoc failed")));
});

test("outside a crew session, or under the session's own opencode, the TUI's part does nothing", async () => {
  delete process.env.AUTODOC_CREW_CONTEXT;
  expect(tui(ctx, { prepare: true, argv: TUI })).toBe(undefined);
  process.env.AUTODOC_CREW_CONTEXT = "/nowhere/.autodoc-crew/s1";
  process.env.AUTODOC_CREW_WAKER = String(process.ppid); // a live process other than this one
  expect(tui(ctx, { prepare: true, argv: TUI })).toBe(undefined);
  delete process.env.AUTODOC_CREW_WAKER;
  await Bun.sleep(50);
  expect(ctx.handlers).toEqual({});
  expect(ctx.made).toEqual([]);
  expect(existsSync(path)).toBe(false);
});

test("stopping it takes its listeners and its socket away, and a plugin loaded again in the same process keeps its own", async () => {
  const first = start();
  expect(Object.keys(ctx.handlers).sort()).toEqual(["permission.asked", "permission.replied", "session.execution.failed", "session.execution.interrupted", "session.execution.succeeded", "session.inbox.enqueued"]);
  expect((lstatSync(path).mode & 0o777).toString(8)).toBe("600");
  // OpenCode loads a changed plugin again in the same TUI: the new one binds the same path while
  // the old one is still stopping, and the old one must leave that socket alone
  const second = tui(ctx, { registerMs: 400, prepare: false, heartbeatMs: 0, argv: TUI });
  stop = second;
  await first();
  expect(existsSync(path)).toBe(true);
  go("ses_a");
  chat("ses_a");
  await until(() => endpoint() === "ses_a");
  expect(await woken("ses_a")).toBe(true);
  await second();
  stop = null;
  expect(existsSync(path)).toBe(false);
  expect(Object.values(ctx.handlers).flat()).toEqual([]);
});

test("the TUI's part is a plugin named autodoc-crew whose setup starts it", () => {
  expect(tuiPart.id).toBe("autodoc-crew");
  delete process.env.AUTODOC_CREW_CONTEXT;
  expect(tuiPart.setup(ctx)).toBe(undefined); // outside a crew session: nothing, as OpenCode calls it
});

// The server's part: the waker's name in the agent's shells.
const serverCtx = () => {
  const s = { hooks: [] };
  s.shell = { hook: async (name, handle) => s.hooks.push([name, handle]) };
  return s;
};

test("the server's part names the session's waker: one an opencode above it named, else its own TUI when it is that TUI's private server", () => {
  const env = { AUTODOC_CREW_CONTEXT: "/nowhere/.autodoc-crew/s1" };
  const own = ["bun", "/$bunfs/root/opencode", "serve", "--stdio", "--port", "0"];
  expect(waker(env, own, 4242)).toBe(4242); // `opencode --standalone` starts its server as its child
  expect(waker({ ...env, AUTODOC_CREW_WAKER: String(process.pid) }, own, 4242)).toBe(process.pid); // an opencode above this one wakes the session
  expect(waker({ ...env, AUTODOC_CREW_WAKER: "2147483646" }, own, 4242)).toBe(4242); // one that has gone names nothing
  expect(waker(env, ["bun", "/$bunfs/root/opencode", "serve", "--service"], 4242)).toBe(null); // a server other clients share
  expect(waker(env, ["bun", "/$bunfs/root/opencode", "serve", "--port", "4096"], 4242)).toBe(null);
  expect(waker(env, own, 1)).toBe(null); // its TUI has gone
  expect(waker({}, own, 4242)).toBe(null); // no crew session
});

test("the server's part puts the waker in every shell's environment, and with none it hooks nothing", async () => {
  const s = serverCtx();
  await server(s, 4242);
  expect(s.hooks.map(([name]) => name)).toEqual(["create.before"]);
  const event = { command: "opencode run hi", cwd: "/w", env: { PATH: "/usr/bin", AUTODOC_CREW_WAKER: "1" } };
  s.hooks[0][1](event);
  expect(event.env).toEqual({ PATH: "/usr/bin", AUTODOC_CREW_WAKER: "4242" });
  const none = serverCtx();
  await server(none, null);
  expect(none.hooks).toEqual([]);
  expect(serverPart.id).toBe("autodoc-crew");
  delete process.env.AUTODOC_CREW_CONTEXT;
  const outside = serverCtx();
  await serverPart.setup(outside); // as OpenCode calls it, outside a crew session
  expect(outside.hooks).toEqual([]);
});

test("the agent's shells get OpenCode's settings as they were before AutoDoc's setup, in its TUI's private server alone", async () => {
  const own = ["bun", "/$bunfs/root/opencode", "serve", "--stdio", "--port", "0"];
  const shared = ["bun", "/$bunfs/root/opencode", "serve", "--service"];
  const env = { AUTODOC_CREW_CONTEXT: "/nowhere/.autodoc-crew/s1", AUTODOC_OPENCODE_CONFIG_BEFORE: "unset" };
  expect(before(env, own)).toBe(null);
  expect(before({ ...env, AUTODOC_OPENCODE_CONFIG_BEFORE: 'set:{"theme":"x"}' }, own)).toBe('{"theme":"x"}');
  expect(before(env, shared)).toBe(undefined); // its shells have their client's environment
  expect(before({ AUTODOC_OPENCODE_CONFIG_BEFORE: "unset" }, own)).toBe(undefined); // no crew session
  expect(before({ AUTODOC_CREW_CONTEXT: "/x" }, own)).toBe(undefined); // a setup that didn't say
  expect(before({ ...env, AUTODOC_OPENCODE_CONFIG_BEFORE: "" }, own)).toBe(undefined); // or said nothing known
  const shell = async (pid, config) => {
    const s = serverCtx();
    await server(s, pid, config);
    const event = { command: "opencode models", cwd: "/w", env: { PATH: "/usr/bin", OPENCODE_CONFIG_CONTENT: '{"mcp":{"autodoc":{}}}' } };
    for (const [, hook] of s.hooks) hook(event);
    return event.env;
  };
  expect(await shell(4242, null)).toEqual({ PATH: "/usr/bin", AUTODOC_CREW_WAKER: "4242" });
  expect(await shell(4242, '{"theme":"x"}')).toEqual({ PATH: "/usr/bin", AUTODOC_CREW_WAKER: "4242", OPENCODE_CONFIG_CONTENT: '{"theme":"x"}' });
  expect(await shell(null, null)).toEqual({ PATH: "/usr/bin" }); // no one process wakes it: the settings all the same
  expect(await shell(4242, undefined)).toEqual({ PATH: "/usr/bin", AUTODOC_CREW_WAKER: "4242", OPENCODE_CONFIG_CONTENT: '{"mcp":{"autodoc":{}}}' });
});
