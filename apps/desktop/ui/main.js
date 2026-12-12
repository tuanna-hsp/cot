const { invoke } = window.__TAURI_INTERNALS__;
const form = document.querySelector("form");
const input = document.querySelector("#server");
const submit = form.querySelector("button");
const error = document.querySelector("#error");
const saved = document.querySelector("#saved");

async function connect(server) {
  error.hidden = true;
  submit.disabled = true;
  submit.textContent = "Connecting…";
  input.value = server.replace(/\/$/, "");
  try {
    await invoke("connect", { server });
  } catch (e) {
    error.textContent = String(e);
    error.hidden = false;
    submit.disabled = false;
    submit.textContent = "Connect";
  }
}

function button(text, label, run) {
  const b = document.createElement("button");
  b.type = "button";
  b.textContent = text;
  if (label) b.ariaLabel = label;
  b.onclick = run;
  return b;
}

function list(servers) {
  saved.hidden = servers.length === 0;
  saved.querySelector("ul").replaceChildren(...servers.map((s) => {
    const li = document.createElement("li");
    const name = s.replace(/\/$/, "");
    li.append(button(name, "", () => connect(s)), button("Remove", `Remove ${name}`, async () => list((await invoke("forget", { server: s })).servers)));
    return li;
  }));
}

form.onsubmit = (e) => { e.preventDefault(); connect(input.value); };

// Go on with the last server, unless the user came here to choose one.
invoke("servers").then(({ servers }) => {
  list(servers);
  if (servers[0] && location.hash !== "#choose") connect(servers[0]);
});
