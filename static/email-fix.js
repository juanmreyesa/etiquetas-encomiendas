// Corrige typos de email en dominios públicos. fixEmail(raw) -> {email, corrected}
const PUBLIC = ["gmail", "hotmail", "outlook", "yahoo", "icloud", "protonmail"];
const FORCE_COM = new Set(["gmail"]); // único TLD real: .com (protonmail.ch e icloud.* no se fuerzan)
const TLD_TYPOS = new Set(["con", "comm", "cim", "vom", "xom", "ocm", "cmo", "coom", "cpm", "clm", "c0m", "coml"]);

function dist(a, b) { // Damerau-Levenshtein
  const d = Array.from({ length: a.length + 1 }, (_, i) => Array.from({ length: b.length + 1 }, (_, j) => (i && j ? 0 : i + j)));
  for (let i = 1; i <= a.length; i++) for (let j = 1; j <= b.length; j++) {
    d[i][j] = Math.min(d[i-1][j] + 1, d[i][j-1] + 1, d[i-1][j-1] + (a[i-1] !== b[j-1] ? 1 : 0));
    if (i > 1 && j > 1 && a[i-1] === b[j-2] && a[i-2] === b[j-1]) d[i][j] = Math.min(d[i][j], d[i-2][j-2] + 1);
  }
  return d[a.length][b.length];
}

export function fixEmail(raw) {
  const e = raw.trim();
  if (e.length > 254) return { email: e, corrected: e !== raw }; // que valide el schema
  const at = e.split("@");
  if (at.length !== 2) return { email: e, corrected: e !== raw };
  const parts = at[1].toLowerCase().replace(/,/g, ".").replace(/^\.+|\.+$/g, "").split(".");
  if (parts.length <= 2 || (parts.length === 3 && parts[1] === "com")) { // nunca subdominios propios
    let label = parts[0];
    if (!PUBLIC.includes(label) && !["mail", "email", "ymail", "gmil"].includes(label) && label.length >= 4) label = PUBLIC.find((p) => dist(label, p) === 1) ?? label;
    if (PUBLIC.includes(label)) {
      let suffix = parts.slice(1).join(".");
      if (FORCE_COM.has(label) || suffix === "" || TLD_TYPOS.has(suffix.split(".").pop())) suffix = "com";
      parts.splice(0, parts.length, label, ...suffix.split("."));
    }
  }
  if (TLD_TYPOS.has(parts.at(-1))) parts[parts.length - 1] = "com";
  const email = `${at[0]}@${parts.join(".")}`;
  return { email, corrected: email !== raw };
}

// Instala el aviso en TODOS los campos de email de la app (sin tocar cada formulario).
// Al salir del campo: corrige el valor, avisa debajo y dispara 'input' para que React/antd se enteren.
export function installEmailFix() {
  const SEL = 'input[type="email"],input[id$="email" i],input[name$="email" i],input[id$="_email" i]';
  const fix = (el) => {
    if (!(el instanceof HTMLInputElement) || !el.matches(SEL) || !el.value) return;
    // Login: no tocar (el email guardado podría ser el 'incorrecto'). Opt-out manual: data-no-email-fix.
    if (el.dataset.noEmailFix != null || el.form?.querySelector('input[autocomplete="current-password"]') ||
      (el.form?.querySelector('input[type="password"]') && !el.form.querySelector('input[autocomplete="new-password"]'))) return;
    const { email, corrected } = fixEmail(el.value);
    if (!corrected) return;
    const before = el.value.trim();
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set.call(el, email);
    el.dispatchEvent(new Event("input", { bubbles: true }));
    if (before === email) return; // solo espacios/mayúsculas: sin aviso
    const note = document.createElement("div");
    note.setAttribute("role", "status");
    note.style.cssText = "font-size:12px;color:#b45309;margin-top:2px";
    note.textContent = `Corregimos tu correo: "${before}" → "${email}". Si no es el correcto, editalo.`;
    el.parentElement?.querySelector("[data-email-fix]")?.remove();
    note.dataset.emailFix = "1";
    el.insertAdjacentElement("afterend", note);
    el.addEventListener("input", () => note.remove(), { once: true });
  };
  const onOut = (ev) => fix(ev.target);
  // Enter con el foco todavía en el campo: no hay focusout, corregimos al enviar.
  const onSubmit = (ev) => ev.target instanceof HTMLFormElement && ev.target.querySelectorAll(SEL).forEach(fix);
  document.addEventListener("focusout", onOut, true);
  document.addEventListener("submit", onSubmit, true);
  return () => {
    document.removeEventListener("focusout", onOut, true);
    document.removeEventListener("submit", onSubmit, true);
  };
}
installEmailFix();
