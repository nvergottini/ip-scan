package main

import "html/template"

// pageData is everything the web page shows.
type pageData struct {
	Presets   []preset // suggestions for the target field; empty without -file
	FileError string   // the preset file could not be read
	Input     string   // target field value: kept only when it was rejected
	Error     string   // the target was rejected
	Report    *report  // nil until a valid target is given
	DNSChoice bool     // offer "Skip DNS lookups" (false with -no-dns)
	NoDNS     bool     // the box is ticked
}

// report is one target's scan results.
type report struct {
	Target, Comment    string
	Show               string // showAll, showAlive or showDead
	ShowFQDN           bool   // false with -no-dns
	NoDNS              bool   // scanned without reverse DNS; the FQDN column stays, empty
	Scanned, Took      string
	CachedUntil        string // empty if caching is off
	Total, Alive, Dead int
	Nav                []navLink
	Rows               []Result // after the show filter
}

type navLink struct {
	Label  string
	Count  int
	URL    string
	Active bool
}

const scanningJS = `var b=this.querySelector('button[type=submit]');b.disabled=true;b.textContent='Scanning…'`

var pageTmpl = template.Must(template.New("page").Parse(`<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{with .Report}}{{.Target}} · {{end}}IP Scan</title>
<style>
  :root {
    --fg: #1f2328; --muted: #59636e; --bg: #fff; --subtle: #f6f8fa; --border: #d1d9e0;
    --accent: #0969da; --button: #1f883d; --button-hover: #1a7f37;
    --alive: #1a7f37; --dead: #cf222e; --dead-text: #8c959f;
    --error-bg: #ffebe9; --error-border: #ff818266;
    --highlight: #ddf4ff; --shadow: 0 8px 24px #8c959f33;
  }
  @media (prefers-color-scheme: dark) {
    :root {
      --fg: #e6edf3; --muted: #9198a1; --bg: #0d1117; --subtle: #151b23; --border: #3d444d;
      --accent: #4493f8; --button: #238636; --button-hover: #2ea043;
      --alive: #3fb950; --dead: #f85149; --dead-text: #6e7681;
      --error-bg: #3c1618; --error-border: #f8514966;
      --highlight: #1f6feb33; --shadow: 0 8px 24px #01040980;
    }
  }
  body { font-family: system-ui, sans-serif; margin: 2rem; color: var(--fg); background: var(--bg); }
  h1 { font-size: 1.4rem; margin-bottom: 1rem; }
  h2 { font-size: 1.15rem; margin: 1.5rem 0 0.5rem; }
  h2 .comment { font-weight: normal; color: var(--muted); }
  form.scan { display: flex; flex-wrap: wrap; gap: 0.4rem; align-items: center; margin: 0; }
  form.scan label { width: 100%; font-size: 0.85rem; color: var(--muted); }
  form.scan label.check { display: flex; align-items: center; gap: 0.4rem; font-size: 0.9rem; color: var(--fg); cursor: pointer; }
  form.scan label.check input { width: auto; margin: 0; }
  input { font: inherit; padding: 0.35rem 0.5rem; border: 1px solid var(--border); border-radius: 6px; background: var(--bg); color: var(--fg); }
  input { width: 22rem; max-width: 100%; box-sizing: border-box; }
  [hidden] { display: none !important; }
  .combo { position: relative; display: flex; flex: 0 1 22rem; max-width: 100%; }
  .combo input { width: 100%; }
  .combo.ready input { padding-right: 2rem; }
  .combo .toggle { position: absolute; top: 1px; right: 1px; bottom: 1px; width: 2rem; padding: 0; border: none; border-radius: 0 5px 5px 0; background: transparent; color: var(--muted); }
  .combo .toggle:hover { background: var(--subtle); }
  .combo ul { position: absolute; top: calc(100% + 2px); left: 0; z-index: 10; min-width: 100%; width: max-content; max-width: min(36rem, 90vw); max-height: 18rem; overflow-y: auto; box-sizing: border-box; margin: 0; padding: 0.25rem 0; list-style: none; border: 1px solid var(--border); border-radius: 6px; background: var(--bg); box-shadow: var(--shadow); }
  .combo li { display: flex; justify-content: space-between; gap: 1.5rem; padding: 0.35rem 0.6rem; cursor: pointer; }
  .combo li:hover { background: var(--subtle); }
  .combo li[aria-selected="true"] { background: var(--highlight); }
  .combo li .comment { color: var(--muted); }
  button { font: inherit; padding: 0.35rem 0.9rem; border: 1px solid var(--button); border-radius: 6px; background: var(--button); color: #fff; cursor: pointer; }
  button:hover { background: var(--button-hover); }
  button:disabled { opacity: 0.6; cursor: progress; }
  p.error { padding: 0.5rem 0.75rem; border: 1px solid var(--error-border); border-radius: 6px; background: var(--error-bg); }
  .toolbar { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 0.5rem; margin: 0.75rem 0; }
  nav { display: flex; flex-wrap: wrap; gap: 0.5rem; }
  nav a { padding: 0.35rem 0.8rem; border: 1px solid var(--border); border-radius: 999px; color: var(--accent); text-decoration: none; }
  nav a:hover { background: var(--subtle); }
  nav a.active { background: var(--accent); border-color: var(--accent); color: #fff; }
  nav .count { opacity: 0.75; margin-left: 0.25rem; }
  form.refresh { margin: 0; }
  p.meta { color: var(--muted); margin: 0.5rem 0 0.75rem; }
  table { border-collapse: collapse; width: 100%; font-variant-numeric: tabular-nums; }
  th, td { text-align: left; padding: 0.4rem 0.75rem; border-bottom: 1px solid var(--border); }
  th { background: var(--subtle); }
  td.dot, th.dot { width: 0.7rem; padding-right: 0; }
  td.dot span { display: inline-block; width: 0.7rem; height: 0.7rem; border-radius: 50%; vertical-align: middle; }
  tr.alive td.dot span { background: var(--alive); }
  tr.dead td.dot span { background: var(--dead); }
  tr.dead td { color: var(--dead-text); }
  td.empty { text-align: center; font-style: italic; color: var(--muted); padding: 1.5rem; }
  .sr { position: absolute; width: 1px; height: 1px; overflow: hidden; clip: rect(0 0 0 0); }
  @media (max-width: 600px) { body { margin: 1rem; } th, td { padding: 0.4rem; } }
</style>
</head>
<body>
<h1>IP Scan</h1>
{{- with .FileError}}
<p class="error" role="alert">{{.}}</p>
{{- end}}
<form class="scan" method="get" action="./" onsubmit="{{.ScanningJS}}">
<label id="target-label" for="target">{{if .Presets}}Choose a saved subnet, or enter an address, subnet or range{{else}}Address, subnet or range{{end}}</label>
<div class="combo">
<input id="target" name="target" value="{{.Input}}" placeholder="192.168.1.0/24 or 192.168.1.10-50" required autocomplete="off" spellcheck="false">
{{- if .Presets}}
<button type="button" class="toggle" tabindex="-1" aria-label="Show saved subnets" hidden>▾</button>
<ul id="presets" role="listbox" aria-labelledby="target-label" hidden>
{{- range $i, $p := .Presets}}
<li id="preset-{{$i}}" role="option" data-value="{{.Target}}"><span>{{.Target}}</span>{{with .Comment}}<span class="comment">{{.}}</span>{{end}}</li>
{{- end}}
</ul>
{{- end}}
</div>
<button type="submit">Scan</button>
{{- if .DNSChoice}}
<label class="check"><input type="checkbox" name="dns" value="off"{{if .NoDNS}} checked{{end}}>Skip DNS lookups</label>
{{- end}}
</form>
{{- if .Presets}}
{{- /* A combo box (the ARIA "editable combobox with list autocomplete"
pattern): typing filters the saved subnets by subnet or comment, the arrow
button shows them all, and picking one scans it. Without JavaScript the
list and button stay hidden and the field works on its own. */}}
<script>
(function () {
  const input = document.getElementById("target");
  const combo = input.parentNode;
  const toggle = combo.querySelector(".toggle");
  const list = document.getElementById("presets");
  const items = Array.from(list.children);
  const text = items.map(li => Array.from(li.children, c => c.textContent).join(" ").toLowerCase());
  let active = -1; // index into shown()

  input.setAttribute("role", "combobox");
  input.setAttribute("aria-autocomplete", "list");
  input.setAttribute("aria-controls", list.id);
  input.setAttribute("aria-expanded", "false");
  toggle.hidden = false;
  combo.classList.add("ready");

  const shown = () => items.filter(li => !li.hidden);
  const isOpen = () => !list.hidden;

  // open shows the items matching the field, or all of them.
  function open(all) {
    const q = all ? "" : input.value.trim().toLowerCase();
    items.forEach((li, i) => { li.hidden = q !== "" && !text[i].includes(q); });
    list.hidden = shown().length === 0;
    input.setAttribute("aria-expanded", String(isOpen()));
    highlight(-1);
  }
  function close() {
    list.hidden = true;
    input.setAttribute("aria-expanded", "false");
    highlight(-1);
  }
  function highlight(i) {
    const v = shown();
    items.forEach(li => li.removeAttribute("aria-selected"));
    active = i >= 0 && i < v.length ? i : -1;
    if (active < 0) {
      input.removeAttribute("aria-activedescendant");
      return;
    }
    v[active].setAttribute("aria-selected", "true");
    input.setAttribute("aria-activedescendant", v[active].id);
    v[active].scrollIntoView({ block: "nearest" });
  }
  function choose(li) {
    input.value = li.dataset.value;
    close();
    input.form.requestSubmit();
  }

  input.addEventListener("input", () => open(false));
  input.addEventListener("click", () => { if (!isOpen()) open(false); });
  input.addEventListener("blur", close);
  input.addEventListener("keydown", e => {
    switch (e.key) {
    case "ArrowDown":
      e.preventDefault();
      if (!isOpen()) { open(false); highlight(0); } else highlight(Math.min(active + 1, shown().length - 1));
      break;
    case "ArrowUp":
      if (isOpen()) { e.preventDefault(); highlight(Math.max(active - 1, 0)); }
      break;
    case "Enter":
      if (isOpen() && active >= 0) { e.preventDefault(); choose(shown()[active]); } else close();
      break;
    case "Escape":
      if (isOpen()) { e.preventDefault(); close(); }
      break;
    }
  });
  // Keep the focus in the field when the list or button is clicked.
  list.addEventListener("mousedown", e => e.preventDefault());
  list.addEventListener("click", e => { const li = e.target.closest("li"); if (li) choose(li); });
  toggle.addEventListener("mousedown", e => e.preventDefault());
  toggle.addEventListener("click", () => {
    if (isOpen()) { close(); } else { input.focus(); open(true); }
  });
})();
</script>
{{- end}}
{{- with .Error}}
<p class="error" role="alert">{{.}}</p>
{{- end}}
{{- with .Report}}
<h2>{{.Target}}{{with .Comment}} <span class="comment">— {{.}}</span>{{end}}</h2>
<div class="toolbar">
<nav>{{range .Nav}}<a href="{{.URL}}"{{if .Active}} class="active" aria-current="page"{{end}}>{{.Label}}<span class="count">{{.Count}}</span></a>{{end}}</nav>
<form class="refresh" method="post" action="refresh" onsubmit="{{$.ScanningJS}}">
<input type="hidden" name="target" value="{{.Target}}">
{{- with .Show}}<input type="hidden" name="show" value="{{.}}">{{end}}
{{- if .NoDNS}}<input type="hidden" name="dns" value="off">{{end}}
<button type="submit">Refresh</button>
</form>
</div>
<p class="meta">Scanned {{.Scanned}} in {{.Took}} · {{.Total}} addresses: {{.Alive}} alive, {{.Dead}} dead{{if .NoDNS}} · DNS lookups skipped{{end}}{{with .CachedUntil}} · cached until {{.}}{{end}}</p>
<table>
<thead><tr><th class="dot"><span class="sr">Indicator</span></th><th>Status</th><th>IP address</th>{{if .ShowFQDN}}<th>FQDN</th>{{end}}</tr></thead>
<tbody>
{{- range .Rows}}
<tr class="{{if .Alive}}alive{{else}}dead{{end}}"><td class="dot"><span aria-hidden="true"></span></td><td>{{if .Alive}}alive{{else}}dead{{end}}</td><td>{{.Addr}}</td>{{if $.Report.ShowFQDN}}<td>{{.FQDN}}</td>{{end}}</tr>
{{- else}}
<tr><td class="empty" colspan="4">No {{.Show}} addresses</td></tr>
{{- end}}
</tbody>
</table>
{{- end}}
</body>
</html>
`))

// ScanningJS disables a form's button while its scan runs, since a scan
// takes a few seconds. It is a method so the template treats it as trusted
// JavaScript rather than escaping it as a string.
func (pageData) ScanningJS() template.JS { return scanningJS }
