"""Corrige typos de email en dominios públicos. fix_email(raw) -> (email, corregido)."""
PUBLIC = ("gmail", "hotmail", "outlook", "yahoo", "icloud", "protonmail")
FORCE_COM = {"gmail"}  # único TLD real: .com (protonmail.ch e icloud.* no se fuerzan)
REAL_NEAR = {"mail", "email", "ymail", "gmil"}  # dominios reales a distancia 1 de uno público
TLD_TYPOS = {"con", "comm", "cim", "vom", "xom", "ocm", "cmo", "coom", "cpm", "clm", "c0m", "coml"}


def _dist(a, b):  # Damerau-Levenshtein (transposición cuenta 1)
    d = [[i + j if i * j == 0 else 0 for j in range(len(b) + 1)] for i in range(len(a) + 1)]
    for i in range(1, len(a) + 1):
        for j in range(1, len(b) + 1):
            d[i][j] = min(d[i-1][j] + 1, d[i][j-1] + 1, d[i-1][j-1] + (a[i-1] != b[j-1]))
            if i > 1 and j > 1 and a[i-1] == b[j-2] and a[i-2] == b[j-1]:
                d[i][j] = min(d[i][j], d[i-2][j-2] + 1)
    return d[-1][-1]


def fix_email(raw):
    e = raw.strip()
    if len(e) > 254:  # no procesar entradas gigantes; que valide el schema
        return e, e != raw
    if e.count("@") != 1:
        return e, e != raw
    local, dom = e.split("@")
    dom = dom.lower()
    parts = dom.replace(",", ".").strip(".").split(".")
    if len(parts) <= 2 or (len(parts) == 3 and parts[1] == "com"):  # gmail.xx / gmail.com.xx; nunca subdominios propios
        label = parts[0]
        if label not in PUBLIC and label not in REAL_NEAR and len(label) >= 4:
            near = [p for p in PUBLIC if _dist(label, p) == 1]
            label = near[0] if near else label
        if label in PUBLIC:
            suffix = ".".join(parts[1:])
            if label in FORCE_COM or suffix == "" or suffix.split(".")[-1] in TLD_TYPOS:
                suffix = "com"
            parts = [label] + suffix.split(".")
    if parts[-1] in TLD_TYPOS:
        parts[-1] = "com"
    out = f"{local}@{'.'.join(parts)}"
    return out, out != raw


