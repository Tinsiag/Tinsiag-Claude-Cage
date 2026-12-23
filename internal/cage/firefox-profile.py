"""Startup preferences shared by the interactive and automated Firefox profiles."""
import json
import os
from pathlib import Path
import re
import sys
import tempfile

# Stripe.js loads a versioned script inside this device-check frame (#1926).
# Leave Firefox's protection enabled for every other URL.
STRIPE_FRAMES = "https://m.stripe.network/inner.html,https://m.stripe.network/out-*.js"
EXCEPTIONS = "urlclassifier.features.fingerprinting.skipURLs"
LANGUAGE = re.compile(r"[A-Za-z]{2,3}(?:-[A-Za-z0-9]{2,8})*")
PREF = re.compile(r"""^\s*user_pref\s*\(\s*["']([^"']+)["']\s*,\s*(.*?)\s*\)\s*;""")


def browser_language():
    language = os.environ.get("BROWSER_LANG", "").strip()
    if not language:
        try:
            lines = Path("/etc/workbench/browser.env").read_text().splitlines()
        except FileNotFoundError:
            return ""
        language = next((line.partition("=")[2].strip() for line in lines if line.startswith("BROWSER_LANG=")), "")
    return language


def language_prefs(language):
    if not LANGUAGE.fullmatch(language):
        return {}
    return {"intl.locale.requested": language,
            "intl.accept_languages": ",".join(dict.fromkeys([language, language.split("-")[0]]))}


def old_language_lines(original):
    # The old shared launchers wrote these settings in a fixed order. The
    # phone Desktop opener wrote just the regional tag after its proxy rules.
    match = re.match(r'user_pref\("intl.accept_languages", "([^"]+)"\);\n'
                     r'user_pref\("intl.locale.requested", "([^"]+)"\);\n'
                     r'user_pref\("browser.shell.checkDefaultBrowser", false\);\n'
                     r'user_pref\("browser.aboutwelcome.enabled", false\);', original)
    if match and language_prefs(match[2]).get("intl.accept_languages") == match[1]:
        return original.splitlines()[:2]
    if original.startswith('user_pref("network.proxy.type", 1);\nuser_pref("network.proxy.socks", "127.0.0.1");\n'):
        match = re.search(r'user_pref\("browser.shell.checkDefaultBrowser", false\);\n'
                          r'(user_pref\("intl.accept_languages", "([a-zA-Z0-9-]+)"\);)\n?\Z', original)
        if match and LANGUAGE.fullmatch(match[2]):
            return [match[1]]
    return ()


def replace_prefs(path, original, lines):
    content = "".join(lines)
    if content == original:
        return
    with tempfile.NamedTemporaryFile(mode="w", dir=path.parent, delete=False) as out:
        out.write(content)
    os.replace(out.name, path)


def prepare(profile, *, language=None, required=None, defaults=None, legacy=()):
    profile.mkdir(mode=0o700, parents=True, exist_ok=True)
    startup, saved = profile / "user.js", profile / "prefs.js"
    original = startup.read_text() if startup.exists() else ""
    stored = saved.read_text() if saved.exists() else ""
    saved_values = {m[1]: m[2] for line in stored.splitlines() if (m := PREF.match(line))}
    required = required or {}
    languages = language_prefs(browser_language() if language is None else language)
    optional = {EXCEPTIONS: STRIPE_FRAMES, **languages}
    old_language = old_language_lines(original) if languages and required else ()
    lines = []
    explicit = set()
    previous = {}
    for line in original.splitlines(keepends=True):
        if line.strip() in legacy:
            continue
        match = PREF.match(line)
        if match:
            key, value = match.groups()
            if key in required:
                continue
            # Only refresh values we generated. Firefox copies them to prefs.js
            # without comments; a different saved value is a user's choice.
            if key in optional and (line.strip() in old_language or line.rstrip().endswith("// default " + value)):
                previous[key] = value
                continue
            explicit.add(key)
        lines.append(line)

    def append(key, value, managed=False):
        if lines and not lines[-1].endswith("\n"):
            lines.append("\n")
        encoded = json.dumps(value)
        suffix = " // default " + encoded if managed else ""
        lines.append(f'user_pref("{key}", {encoded});{suffix}\n')

    for key, value in required.items():
        append(key, value)
    for key, value in (defaults or {}).items():
        if key not in explicit:
            append(key, value)
    for key, value in optional.items():
        if key not in explicit and saved_values.get(key) in (None, previous.get(key)):
            append(key, value, managed=True)
    replace_prefs(startup, original, lines)


if __name__ == "__main__":
    prepare(Path(sys.argv[1]), language=sys.argv[2], required=json.loads(sys.argv[3]))
