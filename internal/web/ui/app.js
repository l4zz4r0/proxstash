"use strict";
// Texts are written in English; MESSAGES (from lang.js) holds the translation
// for the language of this computer.
const L = (k, ...a) => (MESSAGES[k] || k).replace(/\{(\d)\}/g, (_, i) => a[i]);
const LOCALE = LANG !== "en" ? LANG : /^en/.test(navigator.language) ? navigator.language : "en-GB";
document.documentElement.lang = LANG;

let S = {}, page = "home", poll, arch = {dest: null, list: null, err: null, open: new Set(), more: new Set()}, sig = "";

// ---- small helpers
function h(tag, props, ...kids) {
  const e = document.createElement(tag);
  for (const [k, v] of Object.entries(props || {})) {
    if (v == null || v === false) continue;
    if (k.startsWith("on")) e.addEventListener(k.slice(2), v);
    else if (k === "value" || k === "checked" || k === "disabled") e[k] = v;
    else e.setAttribute(k, v === true ? "" : v);
  }
  e.append(...kids.flat(9).filter(x => x != null && x !== false));
  return e;
}
const $ = (r, s) => r.querySelector(s);

class ApiError extends Error { constructor(o) { super(o.error); Object.assign(this, o); } }
async function api(path, body) {
  let r;
  try {
    r = await fetch("/api/" + path, {method: "POST", headers: {"X-ProxStash": "1"}, body: JSON.stringify(body || {})});
  } catch { throw new ApiError({error: L("ProxStash was closed. Open it again from the applications menu."), closed: true}); }
  if (!r.ok && r.status !== 422) throw new ApiError({error: await r.text()});
  const o = await r.json();
  if (r.status === 422) throw new ApiError(o);
  return o;
}

function toast(text, bad) {
  const box = document.getElementById("toasts");
  const t = h("div", {class: "toast" + (bad ? " error" : "")}, text);
  box.append(t);
  // A popover sits above open dialogs.
  box.setAttribute("popover", "manual");
  try { box.hidePopover(); } catch {}
  try { box.showPopover(); } catch {}
  setTimeout(() => { t.remove(); if (!box.children.length) try { box.hidePopover(); } catch {} }, bad ? 9000 : 4500);
}

// busy disables a button while its work is in progress and shows any error.
async function busy(b, text, fn, onErr) {
  const old = b.textContent;
  b.disabled = true; b.textContent = text;
  try { return await fn(); }
  catch (e) { if (onErr) onErr(e); else toast(e.message, true); }
  finally { b.disabled = false; b.textContent = old; }
}

const size = n => { const u = ["B", "KB", "MB", "GB", "TB"]; let i = 0; while (n >= 1000 && i < 4) { n /= 1000; i++; } return n.toLocaleString(LOCALE, {maximumFractionDigits: i ? 1 : 0}) + " " + u[i]; };
const valid = t => t && !t.startsWith("0001");
function when(t) {
  if (!valid(t)) return L("never");
  const d = new Date(t), now = new Date(), day = x => new Date(x.getFullYear(), x.getMonth(), x.getDate());
  const n = Math.round((day(d) - day(now)) / 864e5), hm = d.toLocaleTimeString(LOCALE, {hour: "2-digit", minute: "2-digit"});
  if (n === 0) return L("today at {0}", hm);
  if (n === -1) return L("yesterday at {0}", hm);
  if (n === 1) return L("tomorrow at {0}", hm);
  return L("{0} at {1}", d.toLocaleDateString(LOCALE, {day: "numeric", month: "short", year: d.getFullYear() !== now.getFullYear() ? "numeric" : undefined}), hm);
}
function lasted(r) {
  const s = Math.max(0, Math.round((new Date(valid(r.end) ? r.end : Date.now()) - new Date(r.start)) / 1000));
  return s < 60 ? s + " s" : s < 3600 ? Math.floor(s / 60) + " min " + s % 60 + " s" : Math.floor(s / 3600) + " h " + Math.floor(s % 3600 / 60) + " min";
}
const STATUS = {ok: L("Succeeded"), warning: L("Completed with warnings"), error: L("Failed"), cancelled: L("Cancelled"), running: L("Running"), queued: L("Waiting")};
const statusName = r => r.status === "error" && (r.artifacts || []).length ? L("Incomplete") : STATUS[r.status];
const statusText = r => h("strong", {class: r.status}, statusName(r));
const DAYS = [L("Sunday"), L("Monday"), L("Tuesday"), L("Wednesday"), L("Thursday"), L("Friday"), L("Saturday")];
function schedText(j) {
  const s = j.schedule;
  if (!j.enabled || s.kind === "manual") return L("Only when you start it");
  return {hourly: L("Every hour, at minute {0}", +(s.time || "0:0").split(":")[1]), daily: L("Every day at {0}", s.time),
    weekly: L("Every {0} at {1}", DAYS[s.weekday], s.time), monthly: L("On day {0} of the month at {1}", s.day, s.time)}[s.kind];
}
const kindName = a => a.kind === "config" ? L("Configuration") : (a.kind === "lxc" ? "Container " : "VM ") + a.guest;
const byId = (l, id) => (l || []).find(x => x.id === id);

const KEY_CHANGED = L("This server's identity differs from the one ssh already recorded on this computer (~/.ssh/known_hosts). If you reinstalled it, update that record with ssh first; otherwise someone could be intercepting the connection.");

// ---- forms
function field(name, label, val, o = {}) {
  const c = o.options ? h("select", {name}, o.options.map(([v, t]) => h("option", {value: v, selected: String(v) === String(val)}, t)))
    : o.area ? h("textarea", {name, placeholder: o.ph}) : h("input", {name, type: o.type || "text", placeholder: o.ph, min: o.min, max: o.max, autocomplete: o.type === "password" ? "new-password" : "off", spellcheck: "false"});
  if (!o.options) c.value = val ?? "";
  const line = o.pick ? h("div", {class: "row", style: "flex-wrap:nowrap"}, c, h("button", {type: "button", class: "btn", onclick: async () => { const p = await chooser(c.value, o.pick === "file"); if (p) c.value = p; }}, L("Browse"))) : c;
  return h("label", {class: "f", "data-f": name}, h("span", {}, label), line, o.hint && h("small", {}, o.hint));
}
const check = (name, label, on, hint, type) => h("label", {class: "chk"}, h("input", {type: type || "checkbox", name, checked: !!on}), h("span", {}, label, hint && h("small", {}, hint)));
function values(root) {
  const o = {};
  for (const e of root.querySelectorAll("[name]")) if (e.type !== "radio") o[e.name] = e.type === "checkbox" ? e.checked : e.value;
  return o;
}
const show = (root, name, on) => { for (const e of root.querySelectorAll(`[data-f="${name}"]`)) e.style.display = on ? "" : "none"; };

function dialog(title, body, foot, wide) {
  const d = h("dialog", {class: wide ? "wide" : ""}, h("div", {class: "dh"}, h("h2", {}, title), h("button", {class: "x", "aria-label": L("Close"), onclick: () => d.close()}, "×")),
    h("div", {class: "db"}, body), foot && h("div", {class: "df"}, foot));
  d.addEventListener("close", () => d.remove());
  document.body.append(d);
  d.showModal();
  return d;
}
function ask(title, text, yes, bad) {
  return new Promise(res => {
    let ok = false;
    const d = dialog(title, h("div", {}, text), [h("button", {class: "btn", onclick: () => d.close()}, L("Cancel")),
      h("button", {class: "btn " + (bad ? "bad" : "main"), onclick: () => { ok = true; d.close(); }}, yes)]);
    d.addEventListener("close", () => res(ok));
  });
}
function askPass(text) {
  return new Promise(res => {
    let v = null;
    const f = field("p", "Passphrase", "", {type: "password"});
    const go = () => { v = $(f, "input").value; d.close(); };
    f.addEventListener("keydown", e => { if (e.key === "Enter") go(); });
    const d = dialog(L("Encrypted archive"), [h("p", {}, text), f], [h("button", {class: "btn", onclick: () => d.close()}, L("Cancel")), h("button", {class: "btn main", onclick: go}, L("Open"))]);
    d.addEventListener("close", () => res(v));
  });
}
// withPass retries a request, asking for the passphrase only if it is needed.
const passes = {};
async function withPass(path, q) {
  for (;;) {
    try { return await api(path, {...q, pass: passes[q.path] || ""}); }
    catch (e) {
      if (!e.passphrase) throw e;
      const p = await askPass(passes[q.path] ? L("The passphrase is not correct. Try again.") : L("The saved passphrase does not open this archive. Enter the one used when it was created."));
      if (!p) throw new ApiError({error: L("The passphrase is needed to open this archive")});
      passes[q.path] = p;
    }
  }
}

function chooser(start, files) {
  return new Promise(res => {
    let cur, out = null;
    const box = h("div", {class: "box"}), at = h("code", {}), roots = h("div", {class: "row"}), sel = h("p", {class: "small dim"});
    const join = n => cur.path.endsWith(cur.sep) ? cur.path + n : cur.path + cur.sep + n;
    const go = async p => {
      try { cur = await api("fs", {path: p, files}); } catch (e) { return toast(e.message, true); }
      at.textContent = cur.path;
      roots.replaceChildren(...cur.roots.map(r => h("button", {class: "link small", onclick: () => go(r)}, r)));
      box.replaceChildren(...[cur.parent && h("button", {onclick: () => go(cur.parent)}, L("Parent folder")),
        ...cur.dirs.map(n => h("button", {onclick: () => go(join(n))}, "📁 " + n)),
        ...cur.files.map(n => h("button", {onclick: () => { out = join(n); d.close(); }}, n)),
        !cur.dirs.length && !cur.files.length && h("div", {class: "dim"}, L("Empty folder"))].filter(Boolean));
      box.scrollTop = 0;
    };
    const name = h("input", {placeholder: L("Name of the new folder"), "aria-label": L("Name of the new folder")});
    const d = dialog(files ? L("Choose a file") : L("Choose a folder"), [roots, at, box, !files && h("div", {class: "row", style: "flex-wrap:nowrap"}, name,
      h("button", {class: "btn", onclick: async () => { try { const r = await api("mkdir", {path: cur.path, name: name.value.trim()}); name.value = ""; go(r.path); } catch (e) { toast(e.message, true); } }}, L("Create folder"))), sel],
      [h("button", {class: "btn", onclick: () => d.close()}, L("Cancel")), !files && h("button", {class: "btn main", onclick: () => { out = cur.path; d.close(); }}, L("Use this folder"))]);
    d.addEventListener("close", () => res(out));
    go(start || "");
  });
}

// confirmKey shows a server's identity the first time it is met. A key the user
// already approved with ssh on this computer needs no second confirmation.
async function confirmKey(e) {
  if (e.known === "yes") return true;
  if (e.known === "changed") throw new ApiError({error: KEY_CHANGED});
  return ask(L("Do you confirm the server's identity?"), [h("p", {}, L("This is the first time ProxStash connects here. Compare the fingerprint with the host's own, then confirm. From now on, if it changes, the connection is blocked.")),
    h("p", {class: "msg", style: "margin:14px 0"}, h("code", {}, e.fingerprint)),
    h("p", {class: "small dim"}, L("To read it from the host's console: "), h("code", {}, `ssh-keygen -lf /etc/ssh/ssh_host_${{"ssh-ed25519": "ed25519", "ssh-rsa": "rsa"}[e.keyType] || "ecdsa"}_key.pub`))], L("It is the one, connect"));
}

function authFields(o) {
  return [field("auth", L("Sign in with"), o.auth || "password", {options: [["password", "Password"], ["key", L("SSH key")], ...(S.agent ? [["agent", L("SSH agent of this computer")]] : [])]}),
    field("password", "Password", "", {type: "password", ph: o.hasPassword ? L("Leave empty to keep it") : ""}),
    h("div", {class: "g2", "data-f": "key"}, field("keyPath", L("Private key file"), o.keyPath || "", {pick: "file", ph: "~/.ssh/id_ed25519"}),
      field("keyPassphrase", L("Key passphrase"), "", {type: "password", ph: o.hasKeyPass ? L("Leave empty to keep it") : L("Only if it has one")}))];
}
const syncAuth = r => { const a = values(r).auth; show(r, "password", a === "password"); show(r, "key", a === "key"); };

// identity lets the user drop a server's approved key, for example after a reinstall.
const identity = (o, forget) => o.fingerprint && h("p", {class: "small dim"}, L("Confirmed identity: "), h("code", {}, o.fingerprint), " ", h("button", {type: "button", class: "link", onclick: e => { forget(); e.target.parentNode.textContent = L("At the next check you will be asked to confirm the new identity."); }}, L("Forget")));

// ---- host
function hostForm(o = {}) {
  let key = o.hostKey || "";
  const msg = h("div", {});
  const f = h("form", {class: "db", style: "padding:0", onsubmit: e => { e.preventDefault(); save.click(); }}, h("button", {hidden: true}),
    field("name", L("Name"), o.name, {ph: "pve1"}),
    h("div", {class: "g31"}, field("address", L("Address"), o.address, {ph: "192.168.1.10"}), field("port", L("SSH port"), o.port || 22, {type: "number", min: 1, max: 65535})),
    field("user", L("User"), o.user || "root"), authFields(o),
    check("sudo", L("Use sudo"), o.sudo, L("For a user other than root who can run sudo without a password")),
    identity(o, () => key = ""), msg);
  f.addEventListener("change", () => syncAuth(f)); syncAuth(f);
  const get = () => { const v = values(f); v.port = +v.port; if (o.address && (v.address !== o.address || v.port !== o.port)) key = key === o.hostKey ? "" : key; return {...v, id: o.id || "", hostKey: key}; };
  const save = h("button", {class: "btn main", onclick: () => busy(save, L("Connecting…"), async function go() {
    msg.replaceChildren();
    let info;
    try { info = await api("host/test", get()); }
    catch (e) { if (e.hostKey && await confirmKey(e)) { key = e.hostKey; return go(); } if (e.hostKey) return; throw e; }
    await api("host/save", get());
    d.close(); await refresh();
    toast(info.roles.length ? L("Connected to {0}: {1}", info.hostname, info.version) : L("Connected to {0}, but it is not a Proxmox host", info.hostname));
  }, e => msg.replaceChildren(h("p", {class: "msg error"}, e.message)))}, L("Check and save"));
  const d = dialog(o.id ? L("Edit host") : L("Add a host"), f, [o.id && h("button", {class: "btn bad", onclick: () => remove("host", o, d)}, L("Delete")), h("span", {class: "sp"}), h("button", {class: "btn", onclick: () => d.close()}, L("Cancel")), save]);
}
// parseHosts reads one host per line, as "name address", in either order.
function parseHosts(text) {
  const out = [], bad = [], isAddr = s => /^\d+\.\d+\.\d+\.\d+(:\d+)?$/.test(s) || (s.match(/:/g) || []).length > 1;
  for (const raw of text.split("\n")) {
    const line = raw.replace(/#.*/, "").trim();
    if (!line) continue;
    let w = line.split(/[\s,;=|]+/).filter(Boolean);
    if (w.length === 1) w = [w[0], w[0]];
    if (w.length !== 2) { bad.push(line); continue; }
    let [name, addr] = isAddr(w[0]) && !isAddr(w[1]) ? [w[1], w[0]] : w, port = 22;
    const m = addr.match(/^([^:]+):(\d+)$/);
    if (m) { addr = m[1]; port = +m[2]; }
    out.push({name, address: addr, port});
  }
  return {out, bad};
}
function manyForm() {
  const model = S.hosts.find(x => x.auth === "key") || {auth: "key", keyPath: "~/.ssh/id_ed25519"}, jobs = S.jobs.filter(j => j.config);
  const msg = h("div", {}), f = h("form", {class: "db", style: "padding:0", onsubmit: e => e.preventDefault()},
    field("list", L("Hosts, one per line: name and address"), "", {area: true, ph: "pve1 192.168.1.11\npve2 192.168.1.12"}),
    field("user", L("User"), "root"), authFields({auth: model.auth, keyPath: model.keyPath}),
    field("from", L("Also create a backup for each"), jobs.length ? jobs[jobs.length - 1].id : "", {options: [...jobs.map(j => [j.id, L("Yes, with the settings of “{0}”", j.name)]), ["", L("No, only the hosts")]],
      hint: L("Copies destinations, schedule, encryption and how many to keep. Saves only the configuration, without virtual machines.")}), msg);
  $(f, "textarea").style.minHeight = "150px";
  f.addEventListener("change", () => syncAuth(f)); syncAuth(f);
  const go = h("button", {class: "btn main", onclick: () => busy(go, L("Connecting…"), async () => {
    const v = values(f), {out, bad} = parseHosts(v.list);
    if (bad.length) throw new Error(L("Line not understood: {0}", bad[0]));
    if (!out.length) throw new Error(L("Enter at least one host"));
    const rows = out.map(x => ({...x, text: L("Waiting"), cls: "dim"}));
    const draw = () => msg.replaceChildren(h("table", {}, rows.map(r => h("tr", {}, h("td", {class: "nowrap"}, h("strong", {}, r.name)), h("td", {class: "nowrap"}, r.address + (r.port !== 22 ? ":" + r.port : "")), h("td", {class: r.cls}, r.text)))));
    const set = (r, text, cls) => { r.text = text; r.cls = cls; draw(); };
    const body = r => ({id: "", name: r.name, address: r.address, port: r.port, user: v.user, auth: v.auth, password: v.password, keyPath: v.keyPath, keyPassphrase: v.keyPassphrase, sudo: false, hostKey: r.key || ""});
    draw(); msg.scrollIntoView({block: "nearest"});
    const seen = new Set(S.hosts.map(x => x.address + ":" + x.port));
    for (const r of rows) {
      const k = r.address + ":" + r.port;
      if (seen.has(k)) { r.skip = true; set(r, L("Already present"), "dim"); continue; }
      seen.add(k); set(r, L("Connecting…"), "dim");
      try { await api("host/test", body(r)); }
      catch (e) {
        if (e.closed) throw e;
        if (e.known === "changed") { r.skip = true; set(r, KEY_CHANGED, "error"); }
        else if (e.hostKey) { r.key = e.hostKey; r.print = e.fingerprint; r.known = e.known === "yes"; set(r, r.known ? L("Identity already known") : L("Identity to confirm"), "dim"); }
        else { r.skip = true; set(r, e.message, "error"); }
      }
    }
    const ask1 = rows.filter(r => !r.skip && !r.known);
    if (ask1.length && !await ask(L("Do you confirm the identity of these servers?"), [h("p", {}, L("ssh has not recorded them on this computer yet. Compare the fingerprints with the hosts' own.")),
      ...ask1.map(r => h("p", {class: "msg", style: "margin-top:10px"}, h("strong", {}, r.name), h("br"), h("code", {}, r.print)))], L("They match, continue"))) for (const r of ask1) { r.skip = true; set(r, L("Identity not confirmed"), "warning"); }
    let n = 0;
    for (const r of rows.filter(r => !r.skip)) {
      try {
        const id = await api("host/save", body(r));
        if (v.from) await api("job/clone", {from: v.from, hostId: id});
        n++; set(r, v.from ? L("Host and backup created") : L("Host created"), "ok");
      } catch (e) { if (e.closed) throw e; set(r, e.message, "error"); }
    }
    await refresh();
    toast(L("{0} of {1} hosts added", n, rows.length), n === 0);
  }, e => msg.replaceChildren(h("p", {class: "msg error"}, e.message)))}, L("Add all"));
  const d = dialog(L("Add several hosts"), f, [h("button", {class: "btn", onclick: () => d.close()}, L("Close")), go]);
}
async function startAll() {
  if (!await ask(L("Run all {0} backups?", S.jobs.length), L("Up to 5 run at the same time. You can follow them from this page."), L("Run all"))) return;
  try { for (const j of S.jobs) await api("job/run", {id: j.id}); await refresh(); } catch (e) { toast(e.message, true); }
}
async function remove(kind, o, d, extra) {
  if (!await ask(L("Delete “{0}”?", o.name), extra || L("Backups already saved stay where they are."), L("Delete"), true)) return;
  try { await api(kind + "/delete", {id: o.id}); d && d.close(); await refresh(); toast(L("“{0}” deleted", o.name)); } catch (e) { toast(e.message, true); }
}

// ---- destination
const DT = {folder: L("Folder"), smb: L("Samba share"), sftp: L("SFTP server"), s3: L("S3 storage")};
function destForm(o = {}) {
  let key = o.hostKey || "";
  const msg = h("div", {});
  const f = h("form", {class: "db", style: "padding:0", onsubmit: e => { e.preventDefault(); save.click(); }}, h("button", {hidden: true}),
    field("type", L("Where"), o.type || "folder", {options: [["folder", L("A folder: this computer, a USB disk or a mounted network share")], ["smb", L("A Samba or Windows network share")], ["sftp", L("Another computer or NAS over SFTP")], ["s3", L("S3 storage: Backblaze, Wasabi, MinIO, AWS…")]]}),
    field("name", L("Name"), o.name, {ph: L("Home disk")}),
    h("div", {"data-f": "folder"}, field("folderPath", L("Folder"), o.type === "folder" ? o.path : "", {pick: "dir", ph: S.home + "/Backup/proxmox", hint: L("If it is an external disk or a share, mount it before saving. A hidden file will identify it, so nothing is written when it is not connected.")})),
    h("div", {"data-f": "smb", class: "db", style: "padding:0"},
      h("div", {class: "g31"}, field("smbAddress", "Server", o.type === "smb" ? o.address : "", {ph: "192.168.1.20"}), field("smbPort", L("Port"), o.type === "smb" ? o.port : 445, {type: "number"})),
      h("div", {class: "g2"}, field("share", L("Share"), o.share, {ph: "backup"}), field("smbPath", L("Folder in the share"), o.type === "smb" ? o.path : "", {ph: "proxstash"})),
      h("div", {class: "g2"}, field("smbUser", L("User"), o.type === "smb" ? o.user : ""), field("smbPassword", "Password", "", {type: "password", ph: o.hasPassword ? L("Leave empty to keep it") : ""})),
      field("domain", L("Domain"), o.domain, {ph: L("Optional, usually empty")})),
    h("div", {"data-f": "sftp", class: "db", style: "padding:0"}, h("div", {class: "g31"}, field("address", L("Address"), o.address), field("port", L("Port"), o.port || 22, {type: "number"})), field("user", L("User"), o.user), authFields(o),
      field("sftpPath", L("Folder on the server"), o.type === "sftp" ? o.path : "", {ph: "backup/proxmox"}), identity(o, () => key = "")),
    h("div", {"data-f": "s3", class: "db", style: "padding:0"}, h("div", {class: "g31"}, field("endpoint", L("Service address"), o.endpoint, {ph: "https://s3.eu-central-003.backblazeb2.com"}), field("region", L("Region"), o.region, {ph: "us-east-1"})),
      h("div", {class: "g2"}, field("bucket", "Bucket", o.bucket), field("s3Path", L("Folder in the bucket"), o.type === "s3" ? o.path : "", {ph: L("Optional")})),
      h("div", {class: "g2"}, field("accessKey", L("Access key"), o.accessKey), field("secretKey", L("Secret key"), "", {type: "password", ph: o.hasSecret ? L("Leave empty to keep it") : ""}))), msg);
  const sync = () => { const t = values(f).type; for (const k of ["folder", "smb", "sftp", "s3"]) show(f, k, k === t); syncAuth(f); };
  f.addEventListener("change", sync); sync();
  const get = () => {
    const v = values(f); v.port = +v.port;
    if (v.type === "smb") Object.assign(v, {address: v.smbAddress, port: +v.smbPort, user: v.smbUser, password: v.smbPassword});
    v.path = v[{folder: "folderPath", smb: "smbPath", sftp: "sftpPath", s3: "s3Path"}[v.type]];
    if (o.address && (v.address !== o.address || v.port !== o.port) && key === o.hostKey) key = "";
    return {...v, id: o.id || "", hostKey: key};
  };
  const save = h("button", {class: "btn main", onclick: () => busy(save, L("Trying to write…"), async function go() {
    msg.replaceChildren();
    try { await api("dest/save", get()); }
    catch (e) { if (e.hostKey && await confirmKey(e)) { key = e.hostKey; return go(); } if (e.hostKey) return; throw e; }
    d.close(); arch.dest = null; await refresh(); toast(L("Destination checked and saved"));
  }, e => msg.replaceChildren(h("p", {class: "msg error"}, e.message)))}, L("Check and save"));
  const d = dialog(o.id ? L("Edit destination") : L("Add a destination"), f, [o.id && h("button", {class: "btn bad", onclick: () => remove("dest", o, d)}, L("Delete")), h("span", {class: "sp"}), h("button", {class: "btn", onclick: () => d.close()}, L("Cancel")), save]);
}

// ---- job
function jobForm(o) {
  const isNew = !o, prev = S.jobs[S.jobs.length - 1]; // a new backup starts from the choices of the last one
  o = o || {config: true, encrypt: false, enabled: prev ? prev.enabled : true, hostId: (S.hosts.find(x => !S.jobs.some(j => j.hostId === x.id)) || S.hosts[0]).id, destIds: prev ? prev.destIds : S.dests.length === 1 ? [S.dests[0].id] : [], guests: [], guestMode: "snapshot", schedule: prev ? prev.schedule : {kind: "daily", time: "02:00", weekday: 0, day: 1}, keep: prev ? prev.keep : {last: 3, daily: 7, weekly: 4, monthly: 6}};
  const msg = h("div", {}), guests = h("div", {}), picked = new Set(o.guests || []);
  const gsel = o.allGuests ? "all" : picked.size ? "some" : "none";
  const pw = field("passphrase", L("Encryption passphrase"), "", {type: "password", ph: o.hasPassphrase ? L("Leave empty to keep it") : L("At least 10 characters"), hint: L("Keep it somewhere outside this computer too: without it the backups cannot be opened.")});
  const f = h("form", {class: "db", style: "padding:0", onsubmit: e => { e.preventDefault(); save.click(); }}, h("button", {hidden: true}),
    h("div", {class: "g2"}, field("name", L("Name"), o.name, {ph: L("Home, every night")}), field("hostId", "Host", o.hostId, {options: S.hosts.map(x => [x.id, x.name])})),
    h("fieldset", {}, h("legend", {}, L("What to save")),
      check("config", L("Host configuration"), o.config, L("All of /etc, the cluster database, users, networks, storage, firewall, plus an inventory of disks, packages and hardware")),
      h("div", {"data-f": "cfg", class: "db", style: "padding:0 0 0 27px"}, check("rootHome", L("The whole /root folder too"), o.rootHome),
        h("details", {}, h("summary", {}, L("More paths and exclusions")), h("div", {class: "g2", style: "margin-top:10px"}, field("extraPaths", L("Add paths"), (o.extraPaths || []).join("\n"), {area: true, ph: "/opt/script\n/srv/compose"}), field("excludes", L("Exclude paths"), (o.excludes || []).join("\n"), {area: true, ph: "/etc/cartella-grande"})))),
      h("div", {"data-f": "guests", class: "db", style: "padding:0"}, field("gsel", L("Virtual machines and containers"), gsel, {options: [["none", L("None")], ["all", L("All those present at backup time")], ["some", L("Only the ones I choose")]], hint: L("A full copy of the disks, streamed straight here. It can take a lot of space and several hours.")}),
        guests, h("div", {"data-f": "gmode"}, field("guestMode", L("During the copy"), o.guestMode, {options: [["snapshot", L("Keep them running (recommended)")], ["stop", L("Shut them down and start them again: best consistency")]]})))),
    h("fieldset", {}, h("legend", {}, L("Where to save it")), h("div", {class: "db", style: "padding:0;gap:8px"}, S.dests.map(x => check("dest_" + x.id, x.name, o.destIds.includes(x.id), DT[x.type] + (x.type === "smb" ? ` ${x.address}/${x.share}` : x.type === "s3" ? " " + x.bucket : x.path ? " " + x.path : ""))))),
    h("fieldset", {}, h("legend", {}, L("Protection")), check("encrypt", L("Encrypt backups"), o.encrypt, L("They contain the host's passwords and private keys. Uses the open age format, readable without this program too.")),
      h("div", {"data-f": "pw", class: "db", style: "padding:0"}, pw, field("pass2", L("Repeat the passphrase"), "", {type: "password"}),
        o.hasPassphrase && h("button", {type: "button", class: "link", style: "justify-self:start", onclick: async e => { try { e.target.replaceWith(h("p", {class: "msg"}, h("code", {}, (await api("job/passphrase", {id: o.id})).passphrase))); } catch (x) { toast(x.message, true); } }}, L("Show the current passphrase")))),
    h("fieldset", {}, h("legend", {}, L("When")), h("div", {class: "g2"},
      field("kind", L("Frequency"), o.enabled ? o.schedule.kind : "manual", {options: [["manual", L("Only when I start it")], ["hourly", L("Every hour")], ["daily", L("Every day")], ["weekly", L("Every week")], ["monthly", L("Every month")]]}),
      field("time", L("Time"), o.schedule.time || "02:00", {type: "time"}),
      field("weekday", L("Day"), o.schedule.weekday, {options: [1, 2, 3, 4, 5, 6, 0].map(i => [i, DAYS[i]])}), field("day", L("Day of the month"), o.schedule.day || 1, {type: "number", min: 1, max: 31})),
      h("p", {class: "hint", "data-f": "note"}, S.autostart ? L("If the computer is off at that time, the backup starts as soon as it is on again.") : L("It starts only while ProxStash is open, otherwise the next time you open it. To avoid keeping it open, turn on background backups in Settings."))),
    h("fieldset", {}, h("legend", {}, L("How many to keep")), h("div", {class: "g4"}, field("kLast", L("Latest"), o.keep.last, {type: "number", min: 0}), field("kDaily", L("Daily"), o.keep.daily, {type: "number", min: 0}), field("kWeekly", L("Weekly"), o.keep.weekly, {type: "number", min: 0}), field("kMonthly", L("Monthly"), o.keep.monthly, {type: "number", min: 0})),
      h("p", {class: "hint"}, L("The others are deleted after each successful backup. With all zeros nothing is deleted."))), msg);
  let loaded = "";
  const loadGuests = async id => {
    loaded = id; guests.replaceChildren(h("p", {class: "dim"}, L("Reading the list from the host…")));
    try {
      const r = await api("host/guests", {id});
      if (loaded !== id) return;
      guests.replaceChildren(r.guests.length ? h("div", {class: "box"}, r.guests.map(g => { const c = check("", `${g.id} ${g.name}`, picked.has(g.id), `${g.type === "lxc" ? "Container" : "VM"}, ${size(g.disk)}, ${g.status === "running" ? L("running") : L("stopped")}`); const i = $(c, "input"); i.removeAttribute("name"); i.onchange = () => i.checked ? picked.add(g.id) : picked.delete(g.id); return c; })) : h("p", {class: "dim"}, L("This host has no VMs or containers.")));
    } catch (e) { loaded = ""; guests.replaceChildren(h("p", {class: "msg error"}, e.message)); }
  };
  const sync = e => {
    const v = values(f), host = byId(S.hosts, v.hostId), pve = host.roles && host.roles.includes("pve");
    if (e && e.target.name === "hostId") picked.clear();
    show(f, "cfg", v.config); show(f, "guests", pve); show(f, "gmode", v.gsel !== "none"); show(f, "pw", v.encrypt);
    guests.style.display = v.gsel === "some" ? "" : "none";
    if (pve && v.gsel === "some" && loaded !== v.hostId) loadGuests(v.hostId);
    show(f, "time", v.kind !== "manual"); show(f, "weekday", v.kind === "weekly"); show(f, "day", v.kind === "monthly"); show(f, "note", v.kind !== "manual");
    $(f, '[data-f="time"] span').textContent = v.kind === "hourly" ? L("At the minute shown in") : L("Time");
  };
  f.addEventListener("change", sync); sync();
  const ls = s => s.split("\n").map(x => x.trim()).filter(Boolean);
  const save = h("button", {class: "btn main", onclick: () => busy(save, L("Saving…"), async () => {
    const v = values(f), pve = (byId(S.hosts, v.hostId).roles || []).includes("pve");
    if (v.encrypt && v.passphrase && v.passphrase !== v.pass2) throw new ApiError({error: L("The two passphrases do not match")});
    await api("job/save", {id: o.id || "", name: v.name, hostId: v.hostId, config: v.config, rootHome: v.rootHome, extraPaths: ls(v.extraPaths), excludes: ls(v.excludes),
      allGuests: pve && v.gsel === "all", guests: pve && v.gsel === "some" ? [...picked] : [], guestMode: v.guestMode, destIds: S.dests.filter(x => v["dest_" + x.id]).map(x => x.id),
      encrypt: v.encrypt, passphrase: v.passphrase, enabled: v.kind !== "manual", schedule: {kind: v.kind, time: v.time || "02:00", weekday: +v.weekday, day: +v.day || 1},
      keep: {last: +v.kLast || 0, daily: +v.kDaily || 0, weekly: +v.kWeekly || 0, monthly: +v.kMonthly || 0}});
    d.close(); await refresh(); toast(isNew ? L("Backup created") : L("Backup saved"));
  }, e => { msg.replaceChildren(h("p", {class: "msg error"}, e.message)); msg.scrollIntoView({block: "nearest"}); })}, isNew ? L("Create backup") : L("Save"));
  const d = dialog(isNew ? L("New backup") : L("Edit backup"), f, [!isNew && h("button", {class: "btn bad", onclick: () => remove("job", o, d, L("Files already saved stay in the destinations. If they are encrypted, first make sure you wrote down the passphrase: it will be deleted from here."))}, L("Delete")), h("span", {class: "sp"}), h("button", {class: "btn", onclick: () => d.close()}, L("Cancel")), save]);
}

// ---- runs
const runName = r => r.kind === "restore" ? L("Restore") : r.kind === "undo" ? L("Undo of a restore") : r.jobName;
async function undoRestore(r, d) {
  if (!await ask(L("Put the previous files back?"), [h("p", {}, L("The files replaced by this restore on {0} go back to what they were. Those that did not exist are removed.", r.hostName)),
    h("p", {style: "margin-top:8px"}, L("A file changed again in the meantime is left alone."))], L("Undo the restore"), true)) return;
  try { const x = await withPass("restore/undo", {id: r.id, path: "undo/" + r.id}); d.close(); await refresh(); runDialog(x.id); } catch (e) { toast(e.message, true); }
}
async function runDialog(id) {
  const body = h("div", {class: "db", style: "padding:0"}), foot = h("div", {class: "row"});
  const d = dialog(L("Details"), body, foot);
  let last = "";
  const tick = async () => {
    if (!d.isConnected) return;
    try {
      const r = await api("run", {id}), s = JSON.stringify(r), live = r.status === "running" || r.status === "queued";
      if (s !== last) {
        last = s;
        body.replaceChildren(...[h("p", {}, h("strong", {}, runName(r)), L(" on "), r.hostName), h("p", {}, statusText(r), `, ${when(r.start)}` + (r.status === "queued" ? "" : L(", took {0}", lasted(r)))),
          live && h("p", {class: "msg"}, r.step, r.bytes ? ` (${size(r.bytes)})` : ""),
          r.log && r.log.length ? h("ul", {class: "log"}, r.log.map(l => h("li", {class: {warn: "warning", error: "error"}[l.level] || ""}, h("span", {class: "dim num"}, new Date(l.time).toLocaleTimeString(LOCALE)), h("span", {}, l.text)))) : null,
          r.artifacts && r.artifacts.length ? h("div", {class: "scroll"}, h("table", {}, h("tr", {}, h("th", {}, L("Saved files")), h("th", {}, L("Where")), h("th", {class: "num"}, L("Size"))), r.artifacts.map(a => h("tr", {}, h("td", {}, a.name), h("td", {}, (a.dests || []).map(x => (byId(S.dests, x) || {name: L("deleted")}).name).join(", ")), h("td", {class: "num"}, size(a.size)))))) : null].filter(Boolean));
        foot.replaceChildren(...live ? [h("button", {class: "btn bad", onclick: () => api("run/cancel", {id})}, r.kind ? L("Stop") : L("Cancel backup"))] : [r.canUndo && h("button", {class: "btn bad", onclick: () => undoRestore(r, d)}, L("Undo the restore")), h("button", {class: "btn", onclick: () => d.close()}, L("Close"))].filter(Boolean));
      }
      if (live) setTimeout(tick, 900);
    } catch (e) { toast(e.message, true); }
  };
  tick();
}
async function start(j) {
  try { const r = await api("job/run", {id: j.id}); await refresh(); runDialog(r.id); } catch (e) { toast(e.message, true); }
}

// ---- archives
// deleteArchive asks first, and says so when nothing else would be left.
async function deleteArchive(a) {
  const last = arch.list.filter(x => x.hostName === a.hostName && seriesOf(x) === seriesOf(a)).length === 1;
  if (!await ask(L("Delete this archive?"), [h("p", {}, h("strong", {}, `${a.hostName}, ${kindName(a)}`), ", " + when(a.time)), h("p", {style: "margin:8px 0"}, h("code", {}, a.file), L(" will be permanently deleted from this destination.")),
    last && h("p", {class: "msg warning"}, L("It is the only one of its kind for this host here."))], L("Delete archive"), true)) return false;
  try { await api("archive/delete", {destId: arch.dest, path: a.path}); toast(L("Archive deleted")); }
  catch (e) { toast(e.message, true); return false; }
  arch.list = arch.list.filter(x => x.path !== a.path);
  render();
  return true;
}
function archiveDialog(a) {
  const q = {destId: arch.dest, path: a.path}, out = h("div", {});
  const act = (label, wait, fn, cls) => { const b = h("button", {class: "btn " + (cls || ""), onclick: () => { out.replaceChildren(); busy(b, wait, fn, e => out.replaceChildren(h("p", {class: "msg error"}, e.message))); }}, label); return b; };
  const older = a.kind === "config" ? arch.list.filter(x => x.kind === "config" && x.path !== a.path && x.hostName === a.hostName) : [];
  const before = older.find(x => x.time < a.time) || older[0];
  const cmp = older.length ? h("select", {"aria-label": L("Compare with")}, older.map(x => h("option", {value: x.path, selected: x === before}, `${x.label}, ${when(x.time)}`))) : null;
  const d = dialog(L("{0} of {1}", kindName(a), a.hostName), [h("p", {class: "dim"}, `${when(a.time)}, ${size(a.size)}, ${a.encrypted ? L("encrypted") : L("not encrypted")}`), h("code", {}, a.file),
    h("div", {class: "row"}, a.kind === "config" && act(L("Browse files"), L("Opening…"), async () => { const r = await withPass("archive/open", q); explorer(a, q, r); }, "main"),
      a.kind === "config" && act(L("Restore to the host…"), L("Comparing with the host…"), async () => { const r = await withPass("restore/plan", q); restoreDialog(a, r); }),
      act(L("Check integrity"), L("Reading everything back…"), async () => { const r = await withPass("archive/verify", q); out.replaceChildren(h("p", {class: "msg ok"}, r.message)); }),
      act(a.encrypted ? L("Save a decrypted copy") : L("Save a copy"), L("Copying…"), async () => { const dir = await chooser(S.home); if (!dir) return; const r = await withPass("archive/copy", {...q, dir}); out.replaceChildren(h("p", {class: "msg ok"}, L("Saved in {0}", r.path))); })),
    cmp && h("div", {class: "row", style: "flex-wrap:nowrap"}, cmp, act(L("See what changed"), L("Comparing…"), async () => { const other = cmp.value; const r = await withPass("archive/compare", {...q, other}); changes(a, {...q, other}, r.changes); })),
    a.kind !== "config" && h("p", {class: "small dim"}, L("To restore it: save a copy, upload it to the host's backup storage (usually /var/lib/vz/dump) and use “Restore” in the Proxmox interface.")), out],
    [h("button", {class: "btn bad", onclick: async () => { if (await deleteArchive(a)) d.close(); }}, L("Delete")), h("span", {class: "sp"}), h("button", {class: "btn", onclick: () => d.close()}, L("Close"))]);
}
function explorer(a, q, r) {
  let dir = "files";
  const m = r.manifest, nodes = new Map([["files", new Map()], ["inventory", new Map()]]);
  const put = (path, e) => { const i = path.lastIndexOf("/"), p = path.slice(0, i), n = path.slice(i + 1); if (!nodes.has(p)) { nodes.set(p, new Map()); put(p, {type: "dir"}); } const o = nodes.get(p).get(n); if (!o || o.type === "dir") nodes.get(p).set(n, e); };
  for (const e of m.entries) { const p = "files/" + e.path; if (e.type === "dir" && !nodes.has(p)) nodes.set(p, new Map()); put(p, e); }
  for (const [p, s] of Object.entries(r.inventory)) put(p, {type: "file", size: s});
  const box = h("div", {class: "box"}), at = h("p", {}), view = h("div", {}, h("p", {class: "dim"}, L("Choose a file to see its content.")));
  const find = h("input", {type: "search", placeholder: L("Search by name"), "aria-label": L("Search by name"), oninput: () => draw()});
  const extract = (b, prefixes) => busy(b, L("Extracting…"), async () => { const t = await chooser(S.home); if (!t) return; const x = await withPass("archive/extract", {...q, dir: t, prefixes}); toast(L("{0} files extracted to {1}", x.files, x.path) + (x.skipped.length ? L(". {0} not recreated (links or special files)", x.skipped.length) : "")); });
  const label = p => p.startsWith("files") ? "/" + p.slice(6) : L("Inventory") + "/" + p.slice(10);
  const open = async (p, e, b) => {
    for (const x of box.children) x.removeAttribute("aria-current");
    b.setAttribute("aria-current", "true");
    const head = [h("h3", {style: "overflow-wrap:anywhere"}, label(p)), h("p", {class: "small dim"}, e.link ? L("Link to {0}", e.link) : size(e.size || 0) + (e.mode ? L(", permissions {0}", (e.mode & 4095).toString(8)) : ""))];
    if (e.type !== "file") return view.replaceChildren(...head);
    const x = h("button", {class: "btn", style: "margin:10px 0", onclick: () => extract(x, [p])}, L("Extract this file"));
    view.replaceChildren(...head, h("p", {class: "dim"}, L("Opening…")));
    try { const c = await withPass("archive/file", {...q, member: p}); if (b.hasAttribute("aria-current")) view.replaceChildren(...head, x, c.binary ? h("p", {class: "dim"}, L("Binary file: no preview.")) : h("pre", {tabindex: 0}, c.text || L("(empty)"))); }
    catch (err) { view.replaceChildren(...head, x, h("p", {class: "msg error"}, err.message)); }
  };
  const draw = () => {
    const s = find.value.trim().toLowerCase();
    at.textContent = s ? L("Results") : label(dir);
    let l;
    if (s) { l = []; for (const [p, k] of nodes) for (const [n, e] of k) if (e.type !== "dir" && n.toLowerCase().includes(s) && l.length < 300) l.push([p + "/" + n, e, label(p + "/" + n)]); }
    else l = [...nodes.get(dir)].sort((x, y) => (y[1].type === "dir") - (x[1].type === "dir") || x[0].localeCompare(y[0])).map(([n, e]) => [dir + "/" + n, e, n]);
    box.replaceChildren(...[!s && dir.includes("/") && h("button", {onclick: () => { dir = dir.slice(0, dir.lastIndexOf("/")); draw(); }}, L("Parent folder")),
      ...l.map(([p, e, n]) => { const b = h("button", {onclick: () => { if (e.type === "dir") { dir = p; draw(); } else open(p, e, b); }}, (e.type === "dir" ? "📁 " : "") + n); return b; }), !l.length && h("div", {class: "dim"}, L("Nothing here"))].filter(Boolean));
  };
  const all = h("button", {class: "btn main", onclick: () => extract(all, [])}, L("Extract all"));
  const here = h("button", {class: "btn", onclick: () => extract(here, [dir])}, L("Extract this folder"));
  const d = dialog(L("Files of {0}, {1}", a.hostName, when(a.time)), [m.warnings.length > 0 && h("p", {class: "msg warning"}, m.warnings.join("; ")),
    h("div", {class: "row"}, h("button", {class: "btn", onclick: () => { find.value = ""; dir = "files"; draw(); }}, L("Host files")), h("button", {class: "btn", onclick: () => { find.value = ""; dir = "inventory"; draw(); }}, L("Inventory"))),
    h("div", {class: "ex"}, h("div", {class: "db", style: "padding:0;gap:8px"}, find, at, box), view)], [here, all], true);
  draw();
}
// restoreDialog shows how the host differs from a backup and lets the person
// choose what to put back. Nothing is written before the last confirmation.
function restoreDialog(a, plan) {
  const K = {changed: [L("Different"), "warning"], missing: [L("Missing"), "error"], attributes: [L("Permissions"), "warning"], other: [L("Different"), "warning"]};
  const picked = new Set(), can = plan.items.filter(x => !x.refused), cannot = plan.items.filter(x => x.refused);
  const view = h("div", {}, h("p", {class: "dim"}, L("Choose a file to see what restoring it would change."))), box = h("div", {class: "box"});
  const find = h("input", {type: "search", placeholder: L("Search by name"), "aria-label": L("Search by name"), oninput: () => draw()});
  const count = h("span", {class: "dim", "aria-live": "polite"});
  const open = async (x, b) => {
    for (const e of box.querySelectorAll("[aria-current]")) e.removeAttribute("aria-current");
    b.setAttribute("aria-current", "true");
    const top = [h("h3", {style: "overflow-wrap:anywhere"}, "/" + x.path), x.refused ? h("p", {class: "msg", style: "margin:10px 0"}, L("Only to compare: {0}. To put it back, extract it and follow the guide.", x.refused)) : x.caution && h("p", {class: "msg warning", style: "margin:10px 0"}, x.caution)].filter(Boolean);
    const set = (...y) => { if (b.hasAttribute("aria-current")) view.replaceChildren(...top, ...y); };
    set(h("p", {class: "dim"}, L("Opening…")));
    try {
      const r = await api("restore/diff", {id: plan.id, path: x.path});
      if (r.binary || r.tooBig) return set(h("p", {class: "dim"}, r.binary ? L("Binary file: the content differs.") : L("File too large to show the differences.")));
      if (!(r.lines || []).some(l => l.op === "+" || l.op === "-")) return set(h("p", {class: "dim"}, x.kind === "missing" ? L("(empty)") : L("The content is identical: permissions or owner changed.")));
      set(h("p", {class: "small dim", style: "margin:6px 0"}, h("span", {class: "del"}, "- " + L("on the host now")), "   ", h("span", {class: "add"}, "+ " + L("in the backup"))),
        h("pre", {tabindex: 0}, r.lines.map(l => h("div", {class: {"+": "add", "-": "del"}[l.op] || "dim"}, l.op + " " + l.text))));
    } catch (e) { set(h("p", {class: "msg error"}, e.message)); }
  };
  const row = x => {
    const b = h("button", {onclick: () => open(x, b)}, h("span", {class: K[x.kind][1] + " small"}, K[x.kind][0]), " /" + x.path);
    return h("div", {class: "pick"}, x.refused ? h("span", {class: "nopick"}) : h("input", {type: "checkbox", checked: picked.has(x.path), "aria-label": "/" + x.path, onchange: e => { if (e.target.checked) picked.add(x.path); else picked.delete(x.path); sync(); }}), b);
  };
  const draw = () => {
    const s = find.value.trim().toLowerCase(), f = l => l.filter(x => x.path.toLowerCase().includes(s)), one = f(can), two = f(cannot);
    box.replaceChildren(...[one.length > 0 && h("div", {class: "cap"}, L("Can be restored")), ...one.map(row), two.length > 0 && h("div", {class: "cap"}, L("Only to compare")), ...two.map(row),
      !one.length && !two.length && h("div", {class: "dim"}, L("Nothing here"))].filter(Boolean));
  };
  const next = h("button", {class: "btn main", onclick: () => confirmRestore(a, plan, plan.items.filter(x => picked.has(x.path)), d)}, L("Continue"));
  const sync = () => { next.disabled = !picked.size; count.textContent = picked.size === 1 ? L("1 file chosen") : L("{0} files chosen", picked.size); };
  const d = dialog(L("Restore to {0}", plan.hostName), [h("p", {class: "dim"}, L("Backup of {0}. Files identical on the host: {1}.", when(a.time), plan.same)),
    plan.warnings.map(w => h("p", {class: "msg warning"}, w)),
    plan.items.length ? h("div", {class: "ex"}, h("div", {class: "db", style: "padding:0;gap:8px"}, find, box), view) : h("p", {}, L("No differences: the host has the same files as the backup."))],
    plan.items.length ? [count, h("span", {class: "sp"}), h("button", {class: "btn", onclick: () => d.close()}, L("Close")), next] : null, true);
  draw(); sync();
}
function confirmRestore(a, plan, items, before) {
  const msg = h("div", {}), name = field("confirm", L("To confirm, write the name of the host: {0}", plan.hostName), "");
  const go = h("button", {class: "btn bad", disabled: true, onclick: () => busy(go, L("One moment…"), async () => {
    const r = await api("restore/apply", {id: plan.id, paths: items.map(x => x.path), confirm: $(name, "input").value});
    d.close(); before.close(); for (const o of document.querySelectorAll("dialog")) o.close();
    await refresh(); runDialog(r.id);
  }, e => msg.replaceChildren(h("p", {class: "msg error"}, e.message)))}, L("Restore these files"));
  name.addEventListener("input", () => { go.disabled = $(name, "input").value.trim() !== plan.hostName; });
  name.addEventListener("keydown", e => { if (e.key === "Enter" && !go.disabled) go.click(); });
  const d = dialog(L("Restore these files to {0}?", plan.hostName), [h("div", {class: "box"}, items.map(x => h("div", {style: "overflow-wrap:anywhere"}, "/" + x.path))),
    h("p", {}, L("The current files are first saved on this computer, so you can undo from Activity as long as the host can be reached.")),
    [...new Set(items.map(x => x.caution).filter(Boolean))].map(c => h("p", {class: "msg warning"}, c)), name, msg],
    [h("button", {class: "btn", onclick: () => d.close()}, L("Cancel")), go]);
}
function changes(a, q, list) {
  const view = h("div", {}, h("p", {class: "dim"}, L("Choose a file to see the differences."))), K = {added: [L("New"), "ok"], removed: [L("Removed"), "error"], changed: [L("Changed"), "warning"]};
  const open = async (c, b) => {
    for (const x of box.children) x.removeAttribute("aria-current");
    b.setAttribute("aria-current", "true");
    view.replaceChildren(h("h3", {}, "/" + c.path), h("p", {class: "dim"}, L("Opening…")));
    const set = (...x) => view.replaceChildren(h("h3", {style: "margin-bottom:10px;overflow-wrap:anywhere"}, "/" + c.path), ...x);
    try {
      if (c.type === "link") return set(h("p", {class: "dim"}, L("Link") + ": " + K[c.kind][0].toLowerCase()));
      if (c.kind !== "changed") { const r = await withPass("archive/file", {...q, path: c.kind === "removed" ? q.other : q.path, member: "files/" + c.path}); return set(r.binary ? h("p", {class: "dim"}, L("Binary file.")) : h("pre", {tabindex: 0}, r.text)); }
      const r = await withPass("archive/diff", {...q, member: "files/" + c.path});
      if (r.binary || r.tooBig) return set(h("p", {class: "dim"}, r.binary ? L("Binary file: the content differs.") : L("File too large to show the differences.")));
      if (!(r.lines || []).some(l => l.op === "+" || l.op === "-")) return set(h("p", {class: "dim"}, L("The content is identical: permissions or owner changed.")));
      set(h("pre", {tabindex: 0}, r.lines.map(l => h("div", {class: {"+": "add", "-": "del"}[l.op] || "dim"}, l.op + " " + l.text))));
    } catch (e) { set(h("p", {class: "msg error"}, e.message)); }
  };
  const box = h("div", {class: "box"}, list.map(c => { const b = h("button", {onclick: () => open(c, b)}, h("span", {class: K[c.kind][1] + " small"}, K[c.kind][0]), " /" + c.path); return b; }));
  const n = k => list.filter(c => c.kind === k).length;
  dialog(L("What changed"), list.length ? [h("p", {}, L("{0} changed, {1} new, {2} removed", n("changed"), n("added"), n("removed"))), h("div", {class: "ex"}, box, view)] : h("p", {}, L("No differences: the configuration is identical.")), null, true);
}
async function loadArch() {
  if (!arch.dest || !byId(S.dests, arch.dest)) arch.dest = S.dests[0] && S.dests[0].id;
  if (!arch.dest) return;
  const id = arch.dest;
  arch.list = null; arch.err = null; render();
  try { const r = await api("archives", {destId: id}); if (id !== arch.dest) return; arch.list = r.archives; } catch (e) { arch.err = e.message; }
  if (page === "archives") render();
}

// ---- archive tree: host, then what was saved, then each backup
function groupBy(list, key) {
  const m = new Map();
  for (const x of list) { const k = key(x); if (!m.has(k)) m.set(k, []); m.get(k).push(x); }
  return m;
}
const seriesOf = a => a.kind + "/" + a.guest;
const total = l => size(l.reduce((n, a) => n + a.size, 0));
function node(key, depth, title, list, kids) {
  const open = arch.open.has(key);
  return [h("button", {class: "node d" + depth, "aria-expanded": String(open), onclick: () => { if (open) arch.open.delete(key); else { arch.open.add(key); const only = !depth && groupBy(list, seriesOf); if (only && only.size === 1) arch.open.add(key + "/" + [...only.keys()][0]); } render(); }},
    h("span", {class: "tw", "aria-hidden": "true"}), h("span", {class: "nm"}, title), h("span", {class: "dim"}, list.length === 1 ? L("1 backup") : L("{0} backups", list.length)),
    h("span", {class: "dim"}, L("latest {0}", when(list[0].time))), h("span", {class: "num dim"}, total(list))), open && kids()];
}
function hostNode(host, list) {
  // The archives arrive newest first, and grouping keeps their order.
  const series = [...groupBy(list, seriesOf)].sort((a, b) => (b[1][0].kind === "config") - (a[1][0].kind === "config") || a[1][0].guest - b[1][0].guest);
  return node(host, 0, host, list, () => series.map(([k, l]) => node(host + "/" + k, 1, kindName(l[0]), l, () => leaves(host + "/" + k, l))));
}
function leaves(key, list) {
  const vis = arch.more.has(key) ? list : list.slice(0, 30);
  return [vis.map(a => h("div", {class: "node d2 leaf"}, h("span", {class: "tw"}), h("span", {class: "nm"}, when(a.time)), h("span", {class: "dim"}, (byId(S.jobs, a.jobId) || {name: a.label}).name),
    h("span", {class: "dim"}, a.encrypted ? L("encrypted") : ""), h("span", {class: "num"}, size(a.size)), h("span", {class: "acts"}, h("button", {class: "btn", onclick: () => archiveDialog(a)}, L("Open")),
      h("button", {class: "btn trash", title: L("Delete"), "aria-label": L("Delete {0}, {1}", a.hostName, when(a.time)), onclick: () => deleteArchive(a)})))),
    vis.length < list.length && h("div", {class: "node d2 leaf"}, h("span", {class: "tw"}), h("button", {class: "link", style: "text-align:left", onclick: () => { arch.more.add(key); render(); }}, L("Show {0} more", list.length - vis.length)))];
}

// ---- pages
const head = (t, p, ...b) => h("div", {class: "head"}, h("div", {}, h("h1", {}, t), p && h("p", {}, p)), h("div", {class: "row"}, b));

function unit(j) {
  const runs = S.runs.filter(r => r.jobId === j.id), last = runs[0], live = runs.find(r => r.status === "running" || r.status === "queued"), bays = [];
  const rank = {error: 4, warning: 3, ok: 2, cancelled: 1}, t = new Date();
  for (let i = 27; i >= 0; i--) {
    const day = new Date(t.getFullYear(), t.getMonth(), t.getDate() - i), key = day.toDateString(), name = day.toLocaleDateString(LOCALE, {day: "numeric", month: "long"});
    const of = runs.filter(r => new Date(r.start).toDateString() === key);
    // The most recent finished run decides the day's light, but a failure stays visible until a later success.
    const r = of.find(r => r.status === "running" || r.status === "queued") || of.find(r => rank[r.status] > 1) || of[0];
    bays.push(r ? h("button", {class: "bay", "data-s": r.status, title: `${name}: ${statusName(r).toLowerCase()}`, "aria-label": `${name}: ${statusName(r).toLowerCase()}`, onclick: () => runDialog(r.id)}) : h("span", {class: "bay", title: L("{0}: no backup", name)}));
  }
  const host = byId(S.hosts, j.hostId) || {};
  return h("div", {class: "unit"}, h("div", {class: "what"}, h("h2", {}, j.name), h("p", {class: "small dim"}, `${host.name}. ${schedText(j)}`)),
    h("div", {class: "strip"}, h("div", {class: "bays"}, bays), h("div", {class: "scale"}, h("span", {}, L("28 days")), h("span", {}, L("today")))),
    h("div", {class: "last small"}, live ? [h("strong", {class: "nowrap"}, STATUS[live.status]), h("p", {class: "dim"}, live.step, live.bytes ? ` (${size(live.bytes)})` : "")] : last ? [statusText(last), h("p", {class: "dim"}, when(last.start))] : h("span", {class: "dim"}, L("Never run")),
      !live && valid(j.next) && h("p", {class: "dim"}, L("Next: {0}", when(j.next)))),
    h("div", {class: "row", style: "justify-content:flex-end"}, live ? h("button", {class: "btn", onclick: () => runDialog(live.id)}, L("Follow")) : h("button", {class: "btn main", onclick: () => start(j)}, L("Run now")), h("button", {class: "btn", onclick: () => jobForm(j)}, L("Edit"))));
}
const PAGES = {
  home: [L("Backups"), () => {
    if (!S.jobs.length) {
      const st = [[L("Add a Proxmox host"), L("SSH access is enough. Nothing is installed on the host."), S.hosts.length > 0, L("Add host"), () => hostForm()],
        [L("Choose where to save"), L("A folder on this computer, a USB disk, a network share, an SFTP server or S3 storage."), S.dests.length > 0, L("Add destination"), () => destForm()],
        [L("Create the first backup"), L("Decide what to save, when, and how long to keep it."), false, L("Create backup"), () => jobForm()]], cur = st.findIndex(x => !x[2]);
      return [head(L("Let's protect your hosts"), L("Three steps, then ProxStash takes care of it.")), h("ol", {class: "rack steps"}, st.map((x, i) => h("li", {class: x[2] ? "done" : ""}, h("span", {class: "n"}, i + 1), h("div", {}, h("h2", {}, x[0]), h("p", {class: "dim"}, x[2] ? L("Done") : x[1])), i === cur && h("button", {class: "btn main", onclick: x[4]}, x[3]))))];
    }
    const bad = S.jobs.filter(j => { const r = S.runs.find(r => r.jobId === j.id && ["ok", "warning", "error"].includes(r.status)); return r && r.status === "error"; });
    return [head(bad.length ? (bad.length === 1 ? L("“{0}” needs attention", bad[0].name) : L("{0} backups need attention", bad.length)) : L("Backups"), null, S.jobs.length > 1 && h("button", {class: "btn", onclick: startAll}, L("Run all")), h("button", {class: "btn main", onclick: () => jobForm()}, L("New backup"))), h("div", {class: "rack"}, S.jobs.map(unit))];
  }],
  archives: [L("Archives"), () => {
    if (!S.dests.length) return [head(L("Archives")), h("div", {class: "empty"}, h("h2", {}, L("No destinations")), h("p", {class: "dim"}, L("Add one to see the saved backups here.")), h("button", {class: "btn main", onclick: () => destForm()}, L("Add destination")))];
    const sel = h("select", {"aria-label": L("Destination"), style: "width:auto", onchange: e => { arch.dest = e.target.value; loadArch(); }}, S.dests.map(x => h("option", {value: x.id, selected: x.id === arch.dest}, x.name)));
    const l = arch.list || [], hosts = groupBy(l, a => a.hostName);
    const keys = [...hosts].flatMap(([n, x]) => [n, ...groupBy(x, seriesOf).keys().map(k => n + "/" + k)]), all = hosts.size > 0 && [...hosts.keys()].every(k => arch.open.has(k));
    return [head(L("Archives"), L("Open a backup to browse it, check it, extract its files or compare it with another."), sel,
        hosts.size > 0 && h("button", {class: "btn", onclick: () => { arch.open = new Set(all ? [] : keys); render(); }}, all ? L("Collapse all") : L("Expand all")), h("button", {class: "btn", onclick: loadArch}, L("Refresh"))),
      arch.err ? h("p", {class: "msg error"}, arch.err) : !arch.list ? h("p", {class: "dim"}, L("Reading the list…")) : !l.length ? h("div", {class: "empty"}, h("h2", {}, L("There are no backups here yet")), h("p", {class: "dim"}, L("They will appear after the first run."))) :
        h("div", {class: "tree"}, [...hosts].sort((a, b) => a[0].localeCompare(b[0])).map(([n, x]) => hostNode(n, x)))];
  }],
  hosts: [L("Hosts"), () => [head(L("Hosts"), L("The Proxmox servers to back up."), h("button", {class: "btn", onclick: manyForm}, L("Add several hosts")), h("button", {class: "btn main", onclick: () => hostForm()}, L("Add host"))),
    S.hosts.length ? h("div", {class: "scroll"}, h("table", {}, h("tr", {}, [L("Name"), L("Address"), L("Version"), ""].map(x => h("th", {}, x))), S.hosts.map(o => h("tr", {}, h("td", {}, h("strong", {}, o.name)), h("td", {}, `${o.user}@${o.address}${o.port !== 22 ? ":" + o.port : ""}`), h("td", {}, o.version || L("Not a Proxmox host")), h("td", {class: "num"}, h("button", {class: "btn", onclick: () => hostForm(o)}, L("Edit"))))))) : h("div", {class: "empty"}, h("h2", {}, L("No hosts")), h("p", {class: "dim"}, L("Only SSH access as root is needed, already enabled on Proxmox VE and PBS.")))]],
  dests: [L("Destinations"), () => [head(L("Destinations"), L("The places to save to. Use more than one: if a disk fails, the other copy remains."), h("button", {class: "btn main", onclick: () => destForm()}, L("Add destination"))),
    S.dests.length ? h("div", {class: "scroll"}, h("table", {}, h("tr", {}, [L("Name"), L("Type"), L("Location"), ""].map(x => h("th", {}, x))), S.dests.map(o => h("tr", {}, h("td", {}, h("strong", {}, o.name)), h("td", {class: "nowrap"}, DT[o.type]), h("td", {}, o.type === "folder" ? o.path : o.type === "smb" ? `//${o.address}/${o.share}${o.path ? "/" + o.path : ""}` : o.type === "sftp" ? `${o.user}@${o.address}:${o.path || "~"}` : `${o.bucket}/${o.path}`), h("td", {class: "num"}, h("button", {class: "btn", onclick: () => destForm(o)}, L("Edit"))))))) : h("div", {class: "empty"}, h("h2", {}, L("No destinations")), h("p", {class: "dim"}, L("Start with a folder on this computer.")))]],
  runs: [L("Activity"), () => [head(L("Activity"), L("Backups and restores, latest first.")), S.runs.length ? h("div", {class: "scroll"}, h("table", {}, h("tr", {}, [L("When"), L("Operation"), "Host", L("Result"), L("Duration"), ""].map(x => h("th", {}, x))), S.runs.slice(0, 200).map(r => h("tr", {}, h("td", {class: "nowrap"}, when(r.start)), h("td", {}, runName(r)), h("td", {}, r.hostName), h("td", {}, statusText(r)), h("td", {class: "nowrap"}, r.status === "queued" ? "" : lasted(r)), h("td", {class: "num"}, h("button", {class: "btn", onclick: () => runDialog(r.id)}, L("Details"))))))) : h("div", {class: "empty"}, h("h2", {}, L("No activity yet")), h("p", {class: "dim"}, L("Run a backup and its result will appear here.")))]],
  settings: [L("Settings"), () => {
    const call = (p, q, ok) => async e => { await busy(e.target, L("One moment…"), async () => { await api(p, q); await refresh(); toast(ok); }); };
    return [head(L("Settings")),
      h("div", {class: "sec"}, h("div", {}, h("h2", {}, L("Background backups")), h("p", {}, S.autostart ? L("On: ProxStash starts with the computer and keeps running scheduled backups even with the window closed.") : L("Off: closing the window quits ProxStash completely, and scheduled backups start only while it is open. If you turn them on, it starts with the computer and works even with the window closed."), S.protection === "password" ? L(" With a master password set, though, it stays locked until you enter it.") : "")), S.autostart ? h("button", {class: "btn", onclick: call("app/autostart", {on: false}, L("Background backups turned off"))}, L("Turn off")) : h("button", {class: "btn main", onclick: call("app/autostart", {on: true}, L("Background backups turned on"))}, L("Turn on"))),
      S.canInstall && h("div", {class: "sec"}, h("div", {}, h("h2", {}, L("Applications menu")), h("p", {}, L("Copies the program to your home folder (~/.local/bin) and adds it to the menu."))), h("button", {class: "btn" + (S.installed ? "" : " main"), onclick: call("app/install", {}, L("ProxStash is in the applications menu"))}, S.installed ? L("Update the copy") : L("Add to menu"))),
      h("div", {class: "sec"}, h("div", {}, h("h2", {}, L("Credential protection")), h("p", {}, S.protection === "password" ? L("Host passwords are encrypted with your master password.") : L("Host passwords are encrypted with a key kept in your profile: anyone who can read your files can read them too."))),
        h("div", {class: "row"}, h("button", {class: "btn", onclick: () => protectDialog()}, S.protection === "password" ? L("Change password") : L("Set a password")), S.protection === "password" && h("button", {class: "btn", onclick: async () => { if (await ask(L("Remove the master password?"), L("Scheduled backups will be able to start on their own, but anyone with access to your files will be able to read the host credentials."), L("Remove password"), true)) { try { await api("vault/protect", {password: ""}); await refresh(); toast(L("Master password removed")); } catch (e) { toast(e.message, true); } } }}, L("Remove")))),
      S.autostart && h("div", {class: "sec"}, h("div", {}, h("h2", {}, L("Stop ProxStash")), h("p", {}, L("Also stops the background part, until the next start."))), h("button", {class: "btn bad", onclick: quit}, L("Quit"))),
      h("p", {class: "small dim", style: "margin-top:16px"}, "ProxStash " + S.version + ". " + L("Free software under the MIT licence.") + " ",
        h("button", {class: "link", onclick: async () => { try { await api("app/project"); } catch (e) { toast(e.message, true); } }}, L("Project page, updates and problem reports")))];
  }],
};
function protectDialog() {
  const a = field("a", L("New master password"), "", {type: "password", hint: L("At least 8 characters. If you forget it, you will have to enter hosts and destinations again.")}), b = field("b", L("Repeat it"), "", {type: "password"});
  const ok = h("button", {class: "btn main", onclick: () => busy(ok, L("Saving…"), async () => { const p = $(a, "input").value; if (!p) throw new Error(L("Enter a password")); if (p !== $(b, "input").value) throw new Error(L("The two passwords do not match")); await api("vault/protect", {password: p}); d.close(); await refresh(); toast(L("Master password set")); })}, L("Set password"));
  const d = dialog(L("Master password"), [a, b], [h("button", {class: "btn", onclick: () => d.close()}, L("Cancel")), ok]);
}
async function quit() {
  if (!await ask(L("Quit ProxStash?"), L("Scheduled backups will not start until you open it again.") + (S.runs.some(r => r.status === "running") ? L(" The running backup will be interrupted.") : ""), L("Quit"), true)) return;
  try { await api("app/quit"); } catch {}
  ended(L("ProxStash is closed"), L("You can close this window."));
}
function ended(t, p) {
  alive.close();
  clearTimeout(poll); poll = null; S = {ended: true};
  for (const d of document.querySelectorAll("dialog")) d.close();
  document.getElementById("app").replaceChildren(h("div", {class: "gate"}, h("div", {}, h("img", {src: "icon.svg", alt: ""}), h("h1", {}, t), h("p", {}, p))));
}

// Open for as long as the window is: when it drops, the program knows it was closed.
const alive = new EventSource("/alive");

// ---- frame
function gate() {
  const isNew = S.vault === "new", p = field("p", L("Master password"), "", {type: "password"}), p2 = field("p2", L("Repeat the password"), "", {type: "password"}), msg = h("div", {});
  const err = e => msg.replaceChildren(h("p", {class: "msg error"}, e.message));
  const ways = h("div", {class: "db", style: "padding:0"}, check("way", L("Without a password"), true, L("Nothing to enter when the program starts. Credentials are encrypted, but with a key kept in your profile."), "radio"),
    check("way", L("With a master password"), false, L("Safer: you enter it at every start, and until then scheduled backups wait."), "radio"));
  const go = h("button", {class: "btn main", style: "justify-self:start"}, isNew ? L("Continue") : L("Unlock"));
  const withPw = () => ways.querySelectorAll("input")[1].checked;
  const f = h("form", {class: "db", style: "padding:0", onsubmit: e => { e.preventDefault(); busy(go, L("One moment…"), async () => {
    const v = $(p, "input").value;
    if (isNew) { if (withPw() && !v) throw new Error(L("Enter a password")); if (withPw() && v !== $(p2, "input").value) throw new Error(L("The two passwords do not match")); await api("vault/protect", {password: withPw() ? v : ""}); }
    else await api("vault/unlock", {password: v});
    await refresh();
  }, err); }}, isNew && ways, p, isNew && p2, msg, go);
  const sync = () => { if (isNew) for (const x of [p, p2]) x.style.display = withPw() ? "" : "none"; };
  f.addEventListener("change", sync); sync();
  document.getElementById("app").replaceChildren(h("div", {class: "gate"}, h("div", {}, h("img", {src: "icon.svg", alt: ""}), h("h1", {}, isNew ? L("Welcome to ProxStash") : L("ProxStash is locked")),
    h("p", {class: "dim"}, isNew ? L("Back up your Proxmox hosts to this computer, without installing anything on them. First, choose how to protect the host passwords.") : L("Enter the master password to use the program and resume scheduled backups.")), f)));
  if (!isNew) $(p, "input").focus();
}
function render() {
  if (S.ended) return;
  if (S.vault !== "open") return gate();
  const y = scrollY, foc = document.activeElement, main = $(document, "main"), idx = main && main.contains(foc) ? [...main.querySelectorAll("button,select")].indexOf(foc) : -1;
  const m = h("main", {}, PAGES[page][1]());
  document.getElementById("app").replaceChildren(h("div", {class: "shell"}, h("nav", {class: "rail"}, h("div", {class: "brand"}, h("img", {src: "icon.svg", alt: ""}), "ProxStash"),
    Object.entries(PAGES).map(([k, v]) => [k === "settings" && h("span", {class: "sp"}), h("button", {"aria-current": k === page ? "page" : null, onclick: () => { page = k; scrollTo(0, 0); k === "archives" ? loadArch() : render(); }}, v[0])])), m));
  if (idx >= 0) { const e = m.querySelectorAll("button,select")[idx]; if (e) e.focus({preventScroll: true}); }
  scrollTo(0, y);
}
async function refresh() {
  clearTimeout(poll);
  try {
    const s = await api("state"), n = JSON.stringify(s) + new Date().toDateString();
    S = s;
    if (n !== sig) { sig = n; render(); }
  } catch (e) { if (e.closed) return ended(L("ProxStash is not running"), e.message); toast(e.message, true); }
  poll = setTimeout(refresh, (S.runs || []).some(r => r.status === "running" || r.status === "queued") ? 1200 : 5000);
}
refresh();
