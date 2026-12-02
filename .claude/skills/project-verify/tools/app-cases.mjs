// The harness app cases app.sh runs through app.mjs: the status line pages, Add, Remove and the path allowlist.
import { readFileSync } from "node:fs";
export default async ({ app, call, shot, log, sleep }) => {
  const until = async (what, fn, ...args) => {
    for (let i = 0; i < 80; i++) { const v = await app(fn, ...args).catch(() => null); if (v) return v; await sleep(100); }
    throw new Error("timed out waiting for " + what);
  };
  const idle = () => until("load", doc => !doc.getElementById("gv").inert && doc.getElementById("n-vstatuslines").textContent !== "");
  const nav = async sec => { await app((doc, s) => doc.querySelector(`[data-sec="${s}"]`).click(), sec); await idle(); await sleep(150); };
  const harness = async h => { await app((doc, h) => doc.querySelector(`[data-h="${h}"]`).click(), h); await sleep(100); await idle(); await sleep(150); };
  const view = () => app(doc => ({
    tree: [...doc.querySelectorAll("#tree [data-key]")].map(b => ({ text: b.textContent.trim(), vault: !!b.querySelector("svg") })),
    acts: [...doc.querySelectorAll("#acts button")].map(b => ({ label: b.textContent, off: b.disabled })),
    why: doc.querySelector("#acts .why")?.textContent || "",
    doc: doc.getElementById("doc").textContent.trim().slice(0, 300),
    hist: doc.querySelectorAll("#hist .c").length,
    n: doc.getElementById("n-statusline").textContent, nv: doc.getElementById("n-vstatuslines").textContent,
  }));
  const check = (ok, msg) => { log((ok ? "PASS " : "FAIL ") + msg); if (!ok) throw new Error(msg); };
  const settings = () => JSON.parse(readFileSync(process.env.HOME + "/.claude/settings.json", "utf8"));

  await idle();
  log("== 1. Vault › Status lines lists the scripts, Add enabled");
  await nav("vstatuslines");
  let v = await view(); log(JSON.stringify(v));
  check(v.tree.some(t => t.text === "sl.sh") && v.tree.some(t => t.text === "other.sh"), "both status lines listed");
  check(v.nv === "2", "Status lines count is 2");
  await app(doc => [...doc.querySelectorAll("#tree [data-key]")].find(b => b.textContent.trim() === "sl.sh").click());
  await until("script text", doc => doc.getElementById("doc").textContent.includes("echo hi"));
  v = await view();
  check(v.acts.some(a => a.label === "Add" && !a.off), "Add is enabled before install");
  await shot("1-vault-statuslines");

  log("== 2. Add installs it");
  await app(doc => doc.querySelector('#acts [data-a="slinstall"]').click());
  await sleep(300); await idle();
  check(settings().statusLine?.command === "bash ~/.claude/sl.sh", "settings.json statusLine runs bash ~/.claude/sl.sh");
  await app(doc => [...doc.querySelectorAll("#tree [data-key]")].find(b => b.textContent.trim() === "sl.sh").click());
  await sleep(300);
  v = await view(); log(JSON.stringify(v.acts));
  check(v.acts.some(a => a.label === "Add" && a.off), "Add is disabled once installed");

  log("== 3. Harness › Status line shows Claude's script and its commits");
  await nav("statusline");
  await until("commits", doc => doc.querySelectorAll("#hist .c").length > 0);
  v = await view(); log(JSON.stringify(v));
  check(v.tree.length === 1 && v.tree[0].text.startsWith("bash ~/.claude/sl.sh"), "one leaf naming the command");
  check(v.tree[0].vault, "the leaf carries the vault mark");
  check(v.doc.includes("echo hi"), "the reader shows the script");
  check(v.n === "1", "Status line count is 1");
  await shot("3-harness-statusline");

  for (const h of ["codex", "pi"]) {
    log(`== 4. ${h}: unsupported on both pages`);
    await harness(h);
    await nav("statusline");
    v = await view(); log(JSON.stringify(v));
    check(v.tree.length === 0 && v.doc.startsWith("Unsupported: "), `${h} Status line shows the unsupported reason`);
    check(v.n === "", `${h} Status line count is blank`);
    await shot(`4-${h}-statusline`);
    await nav("vstatuslines");
    v = await view();
    check(v.why.startsWith("Unsupported: ") && !v.acts.some(a => a.label === "Add"), `${h} Vault › Status lines shows the reason instead of Add`);
    await shot(`4-${h}-vault`);
  }

  log("== 5. Remove asks, then runs vault rm");
  await harness("claude");
  await nav("vstatuslines");
  await app(doc => [...doc.querySelectorAll("#tree [data-key]")].find(b => b.textContent.trim() === "other.sh").click());
  await sleep(300);
  await app(doc => doc.querySelector('#acts [data-a="rm"]').click());
  v = await view();
  check(v.doc.includes("goes to the Trash"), "Remove asks first");
  await shot("5-remove-ask");
  await app(doc => doc.querySelector('[data-q="yes"]').click());
  await sleep(300); await idle();
  v = await view(); log(JSON.stringify(v));
  check(!v.tree.some(t => t.text === "other.sh") && v.nv === "1", "other.sh is gone from the vault");
  log("== 5b. Remove of the installed one is refused and says why");
  await app(doc => [...doc.querySelectorAll("#tree [data-key]")].find(b => b.textContent.trim() === "sl.sh").click());
  await sleep(300);
  await app(doc => doc.querySelector('#acts [data-a="rm"]').click());
  await app(doc => doc.querySelector('[data-q="yes"]').click());
  await until("refusal", doc => doc.querySelector("#doc .err"));
  v = await view(); log(v.doc);
  check(v.tree.some(t => t.text === "sl.sh"), "sl.sh stays in the vault");
  await shot("5b-remove-refused");

  log("== 6. the app tool refuses a path no listing named");
  const r = await call("kennel", { args: ["file", "show", process.env.HOME + "/secret.txt"] });
  log(JSON.stringify(r));
  check(r.isError === true, "file show of an unlisted path is an error");
};
