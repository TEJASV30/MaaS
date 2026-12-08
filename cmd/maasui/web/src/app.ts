// MaaS portal UI. Talks to the Go JSON API under /api; every page is rebuilt from the API on navigation.

type Me = { user: string; admin: boolean };
type Model = { name: string; scan_report: string; status: string; hf_repo?: string; revision?: string; detail?: string; default_config?: string };
type GPU = { gpuname: string; max_memory: string; max_cpu: string; gpu_metadata: string; nodepool: string };
type AddReq = { request_id: string; uname: string; model_name: string; preferred_name: string; status: string };
type Variable = { name: string; kind: "vllm" | "extraArg"; open: boolean };
type Req = {
  request_id: string; uname: string; usecasename: string; model_name: string; gpu: string; gpu_count: string;
  served_name: string; fullname_override: string; memory: string; cpu: string; vllm: Record<string, string> | null; extra_args: Record<string, string> | null;
  default_flag: string; request_status: string; dummy_fpn: string; yaml?: string;
};

class ApiError extends Error {}

async function api<T>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response;
  try {
    res = await fetch("/api" + path, {
      method,
      headers: body === undefined ? {} : { "Content-Type": "application/json" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    throw new ApiError("Can't reach the portal server. Check it's running, then reload the page.");
  }
  if (res.status === 401 && path !== "/login") {
    me = null;
    location.hash = "#/login";
    throw new ApiError("Please log in.");
  }
  const text = await res.text();
  const data = text ? JSON.parse(text) : null;
  if (!res.ok) throw new ApiError(data?.error ?? `HTTP ${res.status}`);
  return data as T;
}

// ---- tiny DOM helper: text is always set as text, never parsed as HTML ----
type Child = Node | string | null | undefined | false;
function h<K extends keyof HTMLElementTagNameMap>(tag: K, attrs: Record<string, unknown> = {}, ...kids: Child[]): HTMLElementTagNameMap[K] {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v === undefined || v === null || v === false) continue;
    if (k.startsWith("on") && typeof v === "function") el.addEventListener(k.slice(2), v as EventListener);
    else if (k === "class") el.className = String(v);
    else if (k === "value") (el as HTMLInputElement).value = String(v);
    else el.setAttribute(k, v === true ? "" : String(v));
  }
  for (const c of kids) if (c !== null && c !== undefined && c !== false) el.append(c);
  return el;
}

let me: Me | null = null;
const app = document.getElementById("app")!;
let uid = 0;

// A labelled text box. Every input in the portal is a text box.
function field(label: string, value: string, opts: { hint?: string; placeholder?: string; mono?: boolean; wide?: boolean; area?: boolean; tall?: boolean; required?: boolean; type?: string } = {}) {
  const id = "f" + ++uid;
  const input = opts.area
    ? h("textarea", { id, class: opts.tall ? "tall" : undefined, placeholder: opts.placeholder, spellcheck: "false" })
    : h("input", { id, type: opts.type ?? "text", class: opts.mono ? "mono" : undefined, placeholder: opts.placeholder, required: opts.required, autocomplete: "off", spellcheck: "false" });
  input.value = value;
  const el = h("div", { class: "field" + (opts.wide || opts.area ? " wide" : "") },
    h("label", { for: id }, label), input, opts.hint ? h("span", { class: "hint" }, opts.hint) : null);
  return { el, input };
}

function pill(status: string) {
  const cls = status === "AVAILABLE" || status === "SCAN_PASSED" || status === "YAML_CREATED" || status === "ADDED" ? "ok"
    : status.endsWith("FAILED") || status === "REJECTED" ? "err"
    : status === "SCANNING" || status === "LOAD_TESTING" ? "run" : "";
  return h("span", { class: "pill " + cls }, status.replace(/_/g, " "));
}

function notice(msg: string, kind: "err" | "ok" = "err") {
  return h("p", { class: "notice " + kind, role: kind === "err" ? "alert" : "status" }, msg);
}

function toast(msg: string) {
  const t = h("div", { class: "toast", role: "status" }, msg);
  document.body.append(t);
  setTimeout(() => t.remove(), 2200);
}

function head(title: string, lede?: string, ...actions: Child[]) {
  return h("div", { class: "page-head" }, h("div", {}, h("h1", {}, title), lede ? h("p", { class: "lede" }, lede) : null),
    actions.length ? h("div", { class: "actions" }, ...actions) : null);
}

// Runs an action from a button, showing its error above `where` and disabling the button meanwhile.
async function act(btn: HTMLButtonElement, where: HTMLElement, f: () => Promise<void>) {
  where.querySelector(":scope > .notice")?.remove();
  btn.disabled = true;
  try { await f(); }
  catch (e) { where.prepend(notice((e as Error).message)); }
  finally { btn.disabled = false; }
}

// ---- shell ----

function shell(active: string, content: HTMLElement) {
  const link = (hash: string, label: string) => h("a", { href: hash, "aria-current": active === hash ? "page" : undefined }, label);
  const nav = h("nav", { class: "nav", "aria-label": "Main" },
    h("div", { class: "nav-label" }, "Requests"),
    link("#/requests", "All requests"),
    link("#/requests/new", "New request"),
    h("div", { class: "nav-label" }, "Catalog"),
    link("#/models", "Models"),
    me?.admin ? link("#/gpus", "GPUs & node pools") : null,
    me?.admin ? link("#/variables", "Variables") : null);
  const logout = h("button", { class: "small", onclick: async () => { await api("POST", "/logout"); me = null; location.hash = "#/login"; } }, "Log out");
  app.replaceChildren(h("div", { class: "shell" },
    h("aside", { class: "side" }, brand(), nav,
      h("div", { class: "side-foot" }, h("div", { class: "who" }, h("b", {}, me!.user), me!.admin ? "Administrator" : "Client"), logout)),
    h("main", { class: "main", id: "main", tabindex: "-1" }, content)));
}

function brand() {
  return h("div", { class: "brand" }, h("div", { class: "brand-mark", "aria-hidden": "true" }, "M"), h("div", {}, "MaaS Portal", h("small", {}, "Model as a Service")));
}

// ---- login ----

function loginPage() {
  const user = field("Username", "", { required: true, placeholder: "admin or client" });
  const pass = field("Password", "", { required: true, type: "password" });
  user.input.setAttribute("autocomplete", "username");
  pass.input.setAttribute("autocomplete", "current-password");
  const btn = h("button", { class: "primary", type: "submit" }, "Log in");
  const form = h("form", {}, user.el, pass.el, btn);
  form.addEventListener("submit", e => {
    e.preventDefault();
    act(btn, form, async () => {
      me = await api<Me>("POST", "/login", { username: user.input.value, password: pass.input.value });
      location.hash = "#/requests";
    });
  });
  app.replaceChildren(h("div", { class: "login" }, h("div", { class: "card" }, brand(), form)));
  user.input.focus();
}

// ---- requests ----

async function requestsPage() {
  const rs = await api<Req[]>("GET", "/requests");
  const rows = rs.map(r => {
    const tr = h("tr", { class: "link", tabindex: "0", onclick: () => location.hash = "#/requests/" + r.request_id,
      onkeydown: (e: KeyboardEvent) => { if (e.key === "Enter") location.hash = "#/requests/" + r.request_id; } },
      h("td", {}, h("code", {}, r.request_id)),
      me!.admin ? h("td", {}, r.uname) : null,
      h("td", {}, r.usecasename),
      h("td", {}, h("code", {}, r.model_name)),
      h("td", {}, `${r.gpu} × ${r.gpu_count}`),
      h("td", {}, r.default_flag),
      h("td", {}, r.dummy_fpn || "—"),
      h("td", {}, pill(r.request_status)));
    return tr;
  });
  shell("#/requests", h("div", {},
    head(me!.admin ? "All requests" : "My requests", me!.admin ? "Open a request to fill its closed settings and create the values file." : "Track the models you asked for.",
      h("a", { class: "btn primary", href: "#/requests/new" }, "New request")),
    h("div", { class: "card table-wrap" }, h("table", {},
      h("thead", {}, h("tr", {}, h("th", {}, "Request"), me!.admin ? h("th", {}, "User") : null, h("th", {}, "Use case"), h("th", {}, "Model"),
        h("th", {}, "GPU"), h("th", {}, "Default config"), h("th", {}, "FPN"), h("th", {}, "Status"))),
      h("tbody", {}, ...(rows.length ? rows : [h("tr", {}, h("td", { class: "empty", colspan: "8" }, "No requests yet."))]))))));
}

// The form for one request: GPU & node pool, then model, vllm and extraArgs. Returns the elements and a reader.
function requestForm(r: Partial<Req>, gpus: GPU[], vars: Variable[], models: Model[]) {
  const gpu = field("GPU", r.gpu ?? "", { required: true, placeholder: gpus[0]?.gpuname, hint: "a gpuname from the table below" });
  const count = field("nvidia.com/gpu", r.gpu_count ?? "1", { required: true, hint: "also the tensor parallel size you need" });
  const mem = field("requests.memory", r.memory ?? "", { placeholder: "64Gi" });
  const cpu = field("requests.cpu", r.cpu ?? "", { placeholder: "32" });
  const gpuTable = h("div", { class: "table-wrap" }, h("table", {},
    h("thead", {}, h("tr", {}, h("th", {}, "gpuname"), h("th", {}, "Node pool"), h("th", {}, "Max memory"), h("th", {}, "Max cpu"))),
    h("tbody", {}, ...gpus.map(g => h("tr", {}, h("td", {}, h("code", {}, g.gpuname)), h("td", {}, h("code", {}, g.nodepool)),
      h("td", {}, g.max_memory || "no limit"), h("td", {}, g.max_cpu || "no limit"))))));
  const gpuSection = h("section", { class: "card", "aria-labelledby": "gpu-h" },
    h("h2", { id: "gpu-h" }, "GPU & node pool"), h("p", { class: "section-note" }, "The node pool comes from the GPU you pick."),
    h("div", { class: "grid" }, gpu.el, count.el, mem.el, cpu.el), h("div", { style: "margin-top:16px" }, gpuTable));

  const model = field("Model", r.model_name ?? "", { required: true, mono: true, hint: "available: " + (models.map(m => m.name).join(", ") || "none yet") });
  const usecase = field("Use case name", r.usecasename ?? "", { required: true });
  const fpn = field("FPN (dummy)", r.dummy_fpn ?? "");
  const served = field("servedName", r.served_name ?? "", { required: true, mono: true, placeholder: "lea-qwen3-35b-a3b", hint: "the model name callers use on the endpoint" });
  const fullname = field("fullnameOverride", r.fullname_override ?? "", { mono: true, placeholder: "lea-qwen3-35b-a3b", hint: "deployment name; empty = chart default" });
  const box = (v: Variable, src: Record<string, string> | null | undefined) => {
    const f = field(v.name, src?.[v.name] ?? "", { mono: true, hint: me!.admin && !v.open ? "closed: clients can't see this" : undefined,
      placeholder: v.kind === "extraArg" ? "value, or true for a flag alone" : undefined });
    f.input.dataset.var = v.name;
    f.input.dataset.kind = v.kind;
    if (v.kind === "extraArg") f.el.querySelector("label")!.replaceChildren(h("code", {}, v.name));
    return f.el;
  };
  const vllmVars = vars.filter(v => v.kind === "vllm"), extraVars = vars.filter(v => v.kind === "extraArg");
  const modelSection = h("div", {},
    h("section", { class: "card", "aria-labelledby": "model-h" }, h("h2", { id: "model-h" }, "Model"),
      h("p", { class: "section-note" }, "The deployment names are yours; namespace, image, probes and the rest come from the model's default config."),
      h("div", { class: "grid" }, model.el, usecase.el, fpn.el, served.el, fullname.el)),
    h("section", { class: "card", "aria-labelledby": "vllm-h" }, h("h2", { id: "vllm-h" }, "vllm"),
      h("p", { class: "section-note" }, "Left empty, a setting isn't written and the chart's default applies."),
      h("div", { class: "grid" }, ...vllmVars.map(v => box(v, r.vllm)))),
    extraVars.length ? h("section", { class: "card", "aria-labelledby": "extra-h" }, h("h2", { id: "extra-h" }, "vllm.extraArgs"),
      h("p", { class: "section-note" }, "Each flag is written with its value. Type true to write a flag on its own."),
      h("div", { class: "grid" }, ...extraVars.map(v => box(v, r.extra_args)))) : null);

  const read = (): Partial<Req> => {
    const vllm: Record<string, string> = {}, extra: Record<string, string> = {};
    for (const el of modelSection.querySelectorAll<HTMLInputElement>("input[data-var]")) {
      if (el.value.trim()) (el.dataset.kind === "vllm" ? vllm : extra)[el.dataset.var!] = el.value.trim();
    }
    return { gpu: gpu.input.value, gpu_count: count.input.value, memory: mem.input.value, cpu: cpu.input.value,
      model_name: model.input.value, usecasename: usecase.input.value, dummy_fpn: fpn.input.value,
      served_name: served.input.value, fullname_override: fullname.input.value, vllm, extra_args: extra };
  };
  return { gpuSection, modelSection, read };
}

async function loadFormData() {
  return Promise.all([api<GPU[]>("GET", "/gpus"), api<Variable[]>("GET", "/variables"),
    api<Model[]>("GET", "/models").then(ms => ms.filter(m => m.status === "AVAILABLE"))]);
}

function steps(current: 1 | 2) {
  const li = (n: 1 | 2, label: string) => h("li", { "aria-current": current === n ? "step" : undefined, class: current > n ? "done" : undefined },
    h("span", {}, current > n ? "✓" : String(n)), label);
  return h("ol", { class: "steps", "aria-label": "Steps" }, li(1, "GPU & node pool"), li(2, "Model & vllm"));
}

async function newRequestPage() {
  const [gpus, vars, models] = await loadFormData();
  const form = requestForm({}, gpus, vars, models);
  const wrap = h("div", {});
  const showStep1 = () => {
    const next = h("button", { class: "primary", type: "submit" }, "Next: model →");
    const f = h("form", {}, form.gpuSection, h("div", { class: "form-foot" }, h("span", {}), next));
    f.addEventListener("submit", e => {
      e.preventDefault();
      act(next, wrap, async () => { await api("POST", "/requests/check-gpu", form.read()); showStep2(); });
    });
    wrap.replaceChildren(steps(1), f);
  };
  const showStep2 = () => {
    const submit = h("button", { class: "primary", type: "submit" }, "Submit request");
    const backBtn = h("button", { type: "button", onclick: showStep1 }, "← GPU");
    const r = form.read();
    const f = h("form", {}, h("div", { class: "card facts" }, h("span", {}, "GPU ", h("b", {}, r.gpu ?? "")), h("span", {}, "count ", h("b", {}, r.gpu_count ?? "")),
      r.memory ? h("span", {}, "memory ", h("b", {}, r.memory)) : null, r.cpu ? h("span", {}, "cpu ", h("b", {}, r.cpu)) : null),
      form.modelSection, h("div", { class: "form-foot" }, backBtn, submit));
    f.addEventListener("submit", e => {
      e.preventDefault();
      act(submit, wrap, async () => {
        const created = await api<Req>("POST", "/requests", form.read());
        toast(created.request_id + " submitted");
        location.hash = "#/requests/" + created.request_id;
      });
    });
    wrap.replaceChildren(steps(2), f);
    window.scrollTo(0, 0);
  };
  showStep1();
  shell("#/requests/new", h("div", {}, head("New request", "Pick the GPU first, then the model and its vllm settings."), wrap));
}

async function requestPage(id: string) {
  const [r, [gpus, vars, models]] = await Promise.all([api<Req>("GET", "/requests/" + encodeURIComponent(id)), loadFormData()]);
  const form = requestForm(r, gpus, vars, models);
  const canEdit = me!.admin || r.request_status === "SUBMITTED";
  const save = h("button", { class: "primary", type: "submit", disabled: !canEdit }, "Save changes");
  const left = h("form", {}, form.gpuSection, form.modelSection,
    h("div", { class: "form-foot" }, h("span", { class: "sub" }, canEdit ? "" : "The YAML is created; ask an admin to change this request."), save));
  left.addEventListener("submit", e => {
    e.preventDefault();
    act(save, left, async () => { await api("PUT", "/requests/" + encodeURIComponent(id), form.read()); toast("Saved"); route(); });
  });
  if (!canEdit) for (const el of left.querySelectorAll("input")) el.readOnly = true;

  const right = h("div", {});
  if (me!.admin) {
    const create = h("button", { class: "primary" }, r.yaml ? "Create YAML again" : "Create YAML");
    create.addEventListener("click", () => act(create, right, async () => { await api("POST", `/requests/${encodeURIComponent(id)}/yaml`); toast("YAML created"); route(); }));
    right.append(h("div", { class: "card" }, h("div", { class: "card-head" }, h("h2", {}, "Values file"), create),
      h("p", { class: "section-note" }, "Builds the Helm values from the model's default config, the GPU and this request. Saving changes clears it.")));
  }
  if (r.yaml) {
    const copy = h("button", { class: "small", onclick: async () => { await navigator.clipboard.writeText(r.yaml!); toast("Copied"); } }, "Copy");
    right.append(h("div", { class: "card" }, h("div", { class: "card-head" }, h("h2", {}, h("code", {}, r.request_id + ".yaml")), copy), h("pre", { tabindex: "0" }, r.yaml)));
  }
  shell("#/requests", h("div", {},
    head(r.request_id, undefined, pill(r.request_status)),
    h("div", { class: "card facts" }, h("span", {}, "User ", h("b", {}, r.uname)), h("span", {}, "Use case ", h("b", {}, r.usecasename)),
      h("span", {}, "Default config only ", h("b", {}, r.default_flag))),
    h("div", { class: "split" }, left, right)));
}

// ---- models ----

let pollTimer: number | undefined;

async function modelsPage() {
  const [ms, ars] = await Promise.all([api<Model[]>("GET", "/models"), api<AddReq[]>("GET", "/model-requests")]);
  const main = h("div", {});
  const add = me!.admin ? addModelCard() : null;
  const row = (m: Model) => {
    const busy = m.status === "SCANNING" || m.status === "LOAD_TESTING";
    const cells: Child[] = [
      h("td", {}, h("code", {}, m.name), me!.admin && m.hf_repo ? h("div", { class: "sub" }, `${m.hf_repo} @ ${m.revision}`) : null),
      h("td", {}, m.scan_report ? h("a", { href: `#/models/${encodeURIComponent(m.name)}/report` }, "View report") : h("span", { class: "sub" }, "—")),
      h("td", {}, pill(m.status)),
    ];
    if (me!.admin) {
      const cell = h("td", { class: "admin-cell" });
      const scan = h("button", { class: "small", disabled: busy }, "Run scan");
      const load = h("button", { class: "small", disabled: !(m.status === "SCAN_PASSED" || m.status === "LOAD_TEST_FAILED") }, "Run load test");
      const enc = encodeURIComponent(m.name);
      scan.addEventListener("click", () => act(scan, cell, async () => { await api("POST", `/models/${enc}/scan`); route(); }));
      load.addEventListener("click", () => act(load, cell, async () => { await api("POST", `/models/${enc}/loadtest`); route(); }));
      const cfg = field("Default config (YAML)", m.default_config ?? "", { area: true, tall: true,
        hint: "Everything except nodeSelector, tolerations, resources and vllm." });
      const saveCfg = h("button", { class: "small" }, "Save default config");
      saveCfg.addEventListener("click", () => act(saveCfg, cell, async () => { await api("PUT", `/models/${enc}/config`, { metadata: cfg.input.value }); toast("Saved"); }));
      cell.append(h("div", { class: "actions" }, scan, load),
        h("details", {}, h("summary", {}, "Default config"), cfg.el, h("div", { style: "margin-top:8px" }, saveCfg)),
        m.detail ? h("details", { open: m.status.endsWith("FAILED") }, h("summary", {}, "Last output"), h("pre", { class: "log", tabindex: "0" }, m.detail)) : "");
      cells.push(cell);
    }
    return h("tr", {}, ...cells);
  };
  main.append(
    head("Models", me!.admin ? "A new model stays hidden from clients until its scan and load test pass." : "Models you can request."),
    h("div", { class: "card table-wrap" }, h("table", {},
      h("thead", {}, h("tr", {}, h("th", {}, "Model"), h("th", {}, "Scan report"), h("th", {}, "Status"), me!.admin ? h("th", {}, "Admin") : null)),
      h("tbody", {}, ...(ms.length ? ms.map(row) : [h("tr", {}, h("td", { class: "empty", colspan: "4" }, "No models available yet."))])))));
  main.append(addRequestsCard(ars, add));
  if (add) main.append(add.card); else main.append(requestModelCard());
  shell("#/models", main);
  // Scans and load tests run in the background; refresh while one is going.
  if (ms.some(m => m.status === "SCANNING" || m.status === "LOAD_TESTING")) pollTimer = window.setTimeout(route, 3000);
}

async function reportPage(name: string) {
  const src = `/api/models/${encodeURIComponent(name)}/report`;
  const res = await fetch(src).catch(() => null);
  if (!res?.ok) throw new ApiError(res ? (await res.text()).trim() : "Can't reach the portal server.");
  // srcdoc + sandbox (no allow-same-origin): the report's scripts run in an opaque origin, cut off from the portal.
  const frame = h("iframe", { class: "report-frame", title: `Scan report for ${name}`, sandbox: "allow-scripts allow-popups" }) as HTMLIFrameElement;
  frame.srcdoc = await res.text();
  shell("#/models", h("div", {},
    head(`Scan report · ${name}`, undefined, h("a", { class: "btn", href: src, target: "_blank", rel: "noopener" }, "Open in new tab")),
    h("p", {}, h("a", { href: "#/models" }, "← Back to models")),
    frame));
}

function addModelCard() {
  let requestId = "";
  const repo = field("HF repo id", "", { required: true, mono: true, placeholder: "org/model" });
  const rev = field("Revision", "", { mono: true, placeholder: "main", hint: "tag, branch or commit" });
  const meta = field("Default config (YAML)", "", { area: true, tall: true, placeholder: "namespace: litellm-uat\n\nmodel:\n  path: ...",
    hint: "Everything except nodeSelector, tolerations, resources and vllm, which come from the GPU and the request." });
  const add = h("button", { class: "primary", type: "submit" }, "Add model");
  const card = h("form", { class: "card" }, h("h2", {}, "Add model"),
    h("p", { class: "section-note" }, "Then run the scan (your hf_fetch_scan.sh with garuda) and the load test."),
    h("div", { class: "grid" }, repo.el, rev.el, meta.el), h("div", { class: "form-foot" }, h("span", {}), add));
  card.addEventListener("submit", e => {
    e.preventDefault();
    act(add, card, async () => {
      await api("POST", "/models", { repo: repo.input.value, revision: rev.input.value, metadata: meta.input.value, request_id: requestId });
      toast("Model added");
      route();
    });
  });
  // Fill the form from a client's request; adding the model then marks that request ADDED.
  const prefill = (a: AddReq) => {
    requestId = a.request_id;
    repo.input.value = /^[\w.-]+\/[\w.-]+$/.test(a.model_name) ? a.model_name : ""; // already an HF repo id? else the admin looks it up
    card.querySelector("h2")!.textContent = `Add ${a.model_name} for ${a.request_id} (team name: ${a.preferred_name})`;
    card.scrollIntoView({ behavior: "smooth" });
    meta.input.focus({ preventScroll: true });
  };
  return { card, prefill };
}

// Clients ask for a model they need and the name they'd like; the admin adds or rejects it.
function addRequestsCard(ars: AddReq[], add: ReturnType<typeof addModelCard> | null) {
  const rows = ars.map(a => {
    const cells: Child[] = [h("td", {}, h("code", {}, a.request_id)), me!.admin ? h("td", {}, a.uname) : null,
      h("td", {}, a.model_name), h("td", {}, h("code", {}, a.preferred_name)), h("td", {}, pill(a.status))];
    if (add) {
      const cell = h("td", {});
      if (a.status === "PENDING") {
        const reject = h("button", { class: "small" }, "Reject");
        reject.addEventListener("click", () => act(reject, cell, async () => { await api("POST", `/model-requests/${a.request_id}/reject`); route(); }));
        cell.append(h("div", { class: "actions" }, h("button", { class: "small primary", onclick: () => add.prefill(a) }, "Add model"), reject));
      }
      cells.push(cell);
    }
    return h("tr", {}, ...cells);
  });
  return h("section", { class: "card table-wrap" }, h("h2", {}, me!.admin ? "Model requests from clients" : "My model requests"),
    h("table", { style: "margin-top:12px" },
      h("thead", {}, h("tr", {}, h("th", {}, "Request"), me!.admin ? h("th", {}, "User") : null, h("th", {}, "Model"),
        h("th", {}, "Team name"), h("th", {}, "Status"), add ? h("th", {}, "") : null)),
      h("tbody", {}, ...(rows.length ? rows : [h("tr", {}, h("td", { class: "empty", colspan: "6" }, "No model requests."))]))));
}

function requestModelCard() {
  const model = field("Model", "", { required: true, placeholder: "e.g. Qwen3-Embedding-8B", hint: "the model's own name" });
  const name = field("Team name for it", "", { required: true, mono: true, placeholder: "e.g. lea-qwen3-embed", hint: "what your team wants to call it" });
  const send = h("button", { class: "primary", type: "submit" }, "Send to admin");
  const f = h("form", { class: "card" }, h("h2", {}, "Request a new model"),
    h("p", { class: "section-note" }, "The admin adds it, scans it and load tests it; it shows up above once it's available."),
    h("div", { class: "grid" }, model.el, name.el), h("div", { class: "form-foot" }, h("span", {}), send));
  f.addEventListener("submit", e => {
    e.preventDefault();
    act(send, f, async () => {
      const a = await api<AddReq>("POST", "/model-requests", { model_name: model.input.value, preferred_name: name.input.value });
      toast(a.request_id + " sent to admin");
      route();
    });
  });
  return f;
}

// ---- GPUs ----

async function gpusPage() {
  const gs = await api<GPU[]>("GET", "/gpus");
  const card = (g: GPU | null) => {
    const name = field("gpuname", g?.gpuname ?? "", { required: true, mono: true });
    const pool = field("nodepool", g?.nodepool ?? "", { required: true, mono: true });
    const mem = field("max_memory", g?.max_memory ?? "", { placeholder: "64Gi", hint: "empty = no limit" });
    const cpu = field("max_cpu", g?.max_cpu ?? "", { placeholder: "32", hint: "empty = no limit" });
    const meta = field("gpu_metadata (YAML)", g?.gpu_metadata ?? "", { area: true,
      hint: "Added after nodeSelector. Lines indented two spaces at the top add to nodeSelector; top-level keys like tolerations follow." });
    const save = h("button", { class: g ? "" : "primary", type: "submit" }, g ? "Save" : "Add GPU");
    const f = h("form", { class: "card" }, h("h2", {}, g ? g.gpuname : "Add GPU"), h("div", { class: "grid", style: "margin-top:12px" }, name.el, pool.el, mem.el, cpu.el, meta.el),
      h("div", { class: "form-foot" }, h("span", {}), save));
    f.addEventListener("submit", e => {
      e.preventDefault();
      act(save, f, async () => {
        await api("PUT", "/gpus", { gpuname: name.input.value, nodepool: pool.input.value, max_memory: mem.input.value, max_cpu: cpu.input.value, gpu_metadata: meta.input.value });
        toast("Saved");
        route();
      });
    });
    return f;
  };
  shell("#/gpus", h("div", {}, head("GPUs & node pools", "Each GPU sets the request's node pool, its limits and any extra node settings."),
    ...gs.map(card), card(null)));
}

// ---- variables ----

async function variablesPage() {
  const vs = await api<Variable[]>("GET", "/variables");
  const main = h("div", {});
  const list = (kind: Variable["kind"], title: string) => h("section", { class: "card" }, h("h2", {}, title),
    h("p", { class: "section-note" }, "On: clients fill it in. Off: hidden from clients; only an admin sets it on the request."),
    ...vs.filter(v => v.kind === kind).map(v => {
      const box = h("input", { type: "checkbox", "aria-label": `${v.name} open for clients` }) as HTMLInputElement;
      box.checked = v.open;
      box.addEventListener("change", async () => {
        try { await api("POST", "/variables/toggle", { name: v.name }); toast(`${v.name} ${box.checked ? "opened" : "closed"} for clients`); }
        catch (e) { box.checked = !box.checked; main.prepend(notice((e as Error).message)); }
      });
      return h("div", { class: "var-row" }, h("code", {}, v.name), h("label", { class: "switch" }, box, h("span", { class: "track" }), "Client can edit"));
    }));
  const addForm = (kind: Variable["kind"], placeholder: string) => {
    const name = field(kind === "vllm" ? "New vllm key" : "New extraArgs flag", "", { mono: true, required: true, placeholder });
    const add = h("button", { type: "submit" }, "Add (closed)");
    const f = h("form", { class: "card" }, h("div", { class: "grid" }, name.el), h("div", { class: "form-foot" }, h("span", {}), add));
    f.addEventListener("submit", e => {
      e.preventDefault();
      act(add, f, async () => { await api("POST", "/variables", { name: name.input.value, kind }); toast("Added"); route(); });
    });
    return f;
  };
  main.append(head("Variables", "The settings a request can fill, and which of them clients may edit."),
    h("div", { class: "var-cols" },
      h("div", {}, list("vllm", "vllm"), addForm("vllm", "maxNumQueuedReqs")),
      h("div", {}, list("extraArg", "vllm.extraArgs"), addForm("extraArg", "--enforce-eager"))));
  shell("#/variables", main);
}

// ---- router ----

async function route() {
  clearTimeout(pollTimer);
  const path = location.hash.slice(1) || "/requests";
  if (path === "/login") return loginPage();
  try {
    if (!me) me = await api<Me>("GET", "/me");
    const m = path.match(/^\/requests\/(REQ-\d+)$/);
    let m2: RegExpMatchArray | null;
    if (m) await requestPage(m[1]);
    else if (path === "/requests/new") await newRequestPage();
    else if (path === "/models") await modelsPage();
    else if ((m2 = path.match(/^\/models\/(.+)\/report$/))) await reportPage(decodeURIComponent(m2[1]));
    else if (path === "/gpus" && me.admin) await gpusPage();
    else if (path === "/variables" && me.admin) await variablesPage();
    else await requestsPage();
    document.getElementById("main")?.focus({ preventScroll: true });
  } catch (e) {
    if (!me) return; // api() already sent us to the login page
    const main = document.getElementById("main");
    if (main) main.prepend(notice((e as Error).message));
    else app.replaceChildren(notice((e as Error).message));
  }
}

window.addEventListener("hashchange", route);
route();
