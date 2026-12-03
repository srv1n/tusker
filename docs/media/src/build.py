#!/usr/bin/env python3
"""Build the README diagrams and the social preview image.

Writes <name>.svg and <name>.png into docs/media/. PNGs are rendered with
rsvg-convert at 2x (the social preview at 1x, 1280x640). Fonts: Geist and
Geist Mono must be installed for the PNGs to match.

    python3 docs/media/src/build.py
"""
import base64
import pathlib
import subprocess
from xml.sax.saxutils import escape

OUT = pathlib.Path(__file__).resolve().parent.parent
ICON = OUT / "tusker-icon.png"

SANS = "Geist, Inter, -apple-system, 'Segoe UI', Helvetica, Arial, sans-serif"
MONO = "'Geist Mono', 'JetBrains Mono', 'SF Mono', Menlo, Consolas, monospace"

INK = "#1B1A1F"
MUTED = "#66625D"
FAINT = "#A39E97"
LINE = "#DDD8D0"
GUIDE = "#D6D0C7"
PAPER = "#F4F2EE"
CARD = "#FFFFFF"
BLUE = "#1667E8"
BLUE_BG = "#EAF1FD"
GREEN = "#2C7A4D"
GREEN_BG = "#E6F2EA"
AMBER = "#9C6410"
AMBER_BG = "#FBF0DA"
RED = "#B4463A"


def t(x, y, s, size: float = 14, fill=INK, weight=400, anchor="start", mono=False, ls: float = 0, italic=False):
    fam = MONO if mono else SANS
    extra = f' letter-spacing="{ls}"' if ls else ""
    extra += ' font-style="italic"' if italic else ""
    return (f'<text x="{x}" y="{y}" font-family="{fam}" font-size="{size}" fill="{fill}" '
            f'font-weight="{weight}" text-anchor="{anchor}"{extra}>{escape(s)}</text>')


def label(x, y, s, fill=FAINT, size=11.5, anchor="start"):
    return t(x, y, s.upper(), size=size, fill=fill, mono=True, ls=1.8, weight=500, anchor=anchor)


def canvas(w, h, body, gx=(), gy=(), radius=14):
    guides = "".join(
        f'<line x1="{x}" y1="0" x2="{x}" y2="{h}" stroke="{GUIDE}" stroke-dasharray="3 5"/>' for x in gx
    ) + "".join(
        f'<line x1="0" y1="{y}" x2="{w}" y2="{y}" stroke="{GUIDE}" stroke-dasharray="3 5"/>' for y in gy
    )
    return f'''<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="{w}" height="{h}" viewBox="0 0 {w} {h}">
<defs>
  <filter id="grain" x="0" y="0" width="100%" height="100%">
    <feTurbulence type="fractalNoise" baseFrequency="0.9" numOctaves="2" stitchTiles="stitch"/>
    <feColorMatrix type="matrix" values="0 0 0 0 0.3  0 0 0 0 0.28  0 0 0 0 0.25  0.16 0 0 0 -0.04"/>
  </filter>
  <filter id="shadow" x="-10%" y="-10%" width="120%" height="130%">
    <feGaussianBlur in="SourceAlpha" stdDeviation="7"/>
    <feOffset dy="5"/>
    <feComponentTransfer><feFuncA type="linear" slope="0.07"/></feComponentTransfer>
    <feMerge><feMergeNode/><feMergeNode in="SourceGraphic"/></feMerge>
  </filter>
  <pattern id="hatch" width="7" height="7" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
    <rect width="7" height="7" fill="#F7F5F1"/><line x1="0" y1="0" x2="0" y2="7" stroke="#E6E0D8" stroke-width="2.2"/>
  </pattern>
  <pattern id="hatchAmber" width="7" height="7" patternUnits="userSpaceOnUse" patternTransform="rotate(45)">
    <rect width="7" height="7" fill="#FCF5E6"/><line x1="0" y1="0" x2="0" y2="7" stroke="#F3E3C2" stroke-width="2.2"/>
  </pattern>
  <marker id="arr" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto"><path d="M0 0L10 5L0 10z" fill="#8A857E"/></marker>
  <marker id="arrB" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto"><path d="M0 0L10 5L0 10z" fill="{BLUE}"/></marker>
</defs>
<rect width="{w}" height="{h}" rx="{radius}" fill="{PAPER}"/>
<rect width="{w}" height="{h}" rx="{radius}" filter="url(#grain)"/>
{guides}
{body}
</svg>
'''


def tab(x, y, s, size=12):
    w = len(s) * (size * 0.62 + 2.2) + 26
    return (f'<rect x="{x}" y="{y}" width="{w:.0f}" height="28" fill="url(#hatch)" stroke="{LINE}" stroke-dasharray="3 3"/>'
            + t(x + 13, y + 18.5, s.upper(), size=size, fill=MUTED, mono=True, ls=2.2, weight=500))


def window(x, y, w, h, title="", stroke=LINE, fill=CARD, title_fill=MUTED, bar=True):
    s = f'<g filter="url(#shadow)"><rect x="{x}" y="{y}" width="{w}" height="{h}" rx="8" fill="{fill}" stroke="{stroke}" stroke-width="1.2"/></g>'
    if bar:
        s += "".join(f'<circle cx="{x + 16 + i * 14}" cy="{y + 16}" r="4.3" fill="#E1DCD5"/>' for i in range(3))
        s += t(x + 66, y + 20.5, title, size=11.5, fill=title_fill, mono=True, ls=1.2)
        s += f'<line x1="{x}" y1="{y + 32}" x2="{x + w}" y2="{y + 32}" stroke="#ECE8E2"/>'
    return s


def headline(x, y, s, size=30):
    return t(x, y, s, size=size, weight=700, ls=-0.8)


STATUS = {
    "done": (GREEN_BG, GREEN, GREEN),
    "active": (BLUE_BG, BLUE, BLUE),
    "wait": (CARD, LINE, FAINT),
    "plain": (CARD, LINE, FAINT),
}


def node(x, y, w, name, status, kind, h=48):
    fill, stroke, col = STATUS[kind]
    s = f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="7" fill="{fill}" stroke="{stroke}" stroke-width="1.3"/>'
    s += f'<circle cx="{x + 14}" cy="{y + 18}" r="3.6" fill="{col}"/>'
    s += t(x + 25, y + 22.5, name, size=13.5, weight=600)
    s += t(x + 25, y + 39, status.upper(), size=10, fill=col, mono=True, ls=1.2, weight=500)
    return s


def curve(x1, y1, x2, y2, marker="arr", color="#8A857E", dash=False):
    mx = (x1 + x2) / 2
    d = ' stroke-dasharray="4 4"' if dash else ""
    return (f'<path d="M{x1} {y1}C{mx} {y1} {mx} {y2} {x2 - 3} {y2}" fill="none" stroke="{color}" '
            f'stroke-width="1.4"{d} marker-end="url(#{marker})"/>')


def line(x1, y1, x2, y2, dash=True, marker="arr"):
    d = ' stroke-dasharray="4 4"' if dash else ""
    return f'<path d="M{x1} {y1}L{x2} {y2}" stroke="#8A857E" stroke-width="1.4"{d} marker-end="url(#{marker})"/>'


# ---------------------------------------------------------------- diagrams

def overview():
    b = tab(40, 36, "How Tusker works")
    b += headline(40, 106, "From a conversation to checked, finished work")
    steps = [
        ("01 · chat", "Talk it through", ["Agree on what to", "build, and why."], "you + agent", None),
        ("02 · docs/", "Write it down", ["Decisions and specs", "saved as Markdown."], "agent", None),
        ("03 · tasks/", "Split it up", ["Small tasks, each", "with its own checks."], "agent", None),
        ("04 · git", "Do the work", ["Agents take ready", "tasks, several at once."], "agents", BLUE),
        ("05 · done", "Check it", ["Closes only when", "its checks pass."], "tusker", GREEN),
    ]
    for i, (wt, title, body, who, accent) in enumerate(steps):
        x = 40 + i * 196
        b += window(x, 146, 176, 196, wt, stroke=accent or LINE)
        b += t(x + 18, 210, title, size=17, weight=650)
        b += t(x + 18, 238, body[0], size=13.5, fill=MUTED)
        b += t(x + 18, 258, body[1], size=13.5, fill=MUTED)
        b += f'<line x1="{x + 18}" y1="298" x2="{x + 158}" y2="298" stroke="#ECE8E2"/>'
        b += label(x + 18, 322, who, fill=accent or FAINT, size=10.5)
        if i < 4:
            b += line(x + 178, 244, x + 194, 244, dash=False)
    b += '<path d="M912 344C912 396 716 396 716 350" fill="none" stroke="#8A857E" stroke-width="1.4" stroke-dasharray="4 4" marker-end="url(#arr)"/>'
    b += label(814, 418, "check fails → agent fixes → try again", anchor="middle", size=10.5)
    b += t(40, 404, "Every step leaves a file in your repo.", size=14, fill=MUTED)
    b += t(40, 424, "The next agent starts where the last one stopped.", size=14, fill=MUTED)
    return canvas(1040, 452, b, gx=(30,), gy=(130, 372))


def why():
    b = tab(40, 36, "Why")
    b += headline(40, 106, "One shared plan, not one per agent")
    b += label(40, 154, "Without Tusker")
    b += window(40, 168, 220, 118, "agent a · private")
    b += t(58, 228, "to-do list in the chat", size=13.5, fill=MUTED)
    b += t(58, 250, "notes in its own folder", size=13.5, fill=MUTED)
    b += window(290, 168, 220, 118, "agent b · private")
    b += t(308, 228, "its own to-do list", size=13.5, fill=MUTED)
    b += t(308, 250, "its own notes", size=13.5, fill=MUTED)
    b += t(275, 234, "?", size=20, fill=FAINT, anchor="middle", weight=600)
    for i, s in enumerate(["Lost when a long chat is shortened", "B can't see what A decided",
                           "You can't easily see it either", "Switch tools, start over"]):
        b += t(40, 326 + i * 26, "–", size=14, fill=RED, mono=True)
        b += t(60, 326 + i * 26, s, size=14, fill=MUTED)

    b += label(560, 154, "With Tusker", fill=GREEN)
    for i, (name, fill, stroke) in enumerate([("Claude Code", BLUE_BG, BLUE), ("Codex", BLUE_BG, BLUE), ("You", AMBER_BG, AMBER)]):
        x = 560 + i * 150
        b += f'<rect x="{x}" y="168" width="136" height="34" rx="17" fill="{fill}" stroke="{stroke}" stroke-width="1.2"/>'
        b += t(x + 68, 190, name, size=13.5, weight=600, anchor="middle")
        b += line(x + 68, 204, x + 68, 228, dash=True)
    b += window(560, 232, 440, 150, "your-repo/.tusker", stroke=GREEN)
    rows = [("knowledge/", "docs and decisions"), ("work/tasks/", "one file per task"),
            ("work/waves/", "tasks in order"), ("work/gates/", "waiting on you")]
    for i, (a, c) in enumerate(rows):
        y = 290 + i * 24
        b += t(580, y, a, size=13, mono=True)
        b += t(720, y, c, size=13.5, fill=MUTED)
    for i, s in enumerate(["Survives any chat", "Same plan for every agent and person", "Reviewed in pull requests, like code"]):
        b += t(560, 418 + i * 26, "+", size=14, fill=GREEN, mono=True, weight=600)
        b += t(580, 418 + i * 26, s, size=14, fill=MUTED)
    return canvas(1040, 500, b, gx=(530,), gy=(130,))


def waves():
    b = tab(40, 36, "Waves")
    b += headline(40, 106, "Why not just a folder of Markdown tickets?")

    b += label(40, 154, "Plain tickets")
    b += window(40, 168, 450, 236, "tickets/")
    for i, f in enumerate(["schema.md", "api.md", "server.md", "signin-screen.md", "e2e-test.md"]):
        y = 226 + i * 34
        b += f'<rect x="58" y="{y - 20}" width="414" height="28" rx="5" fill="#FAF9F7" stroke="#EEEAE4"/>'
        b += t(72, y - 1, f, size=13, mono=True)
        b += t(456, y - 1, "status: todo", size=11.5, fill=FAINT, mono=True, anchor="end")

    b += label(550, 154, "A Tusker wave", fill=BLUE)
    b += window(550, 168, 450, 236, "W-1 · sign-in", stroke=BLUE)
    b += node(566, 262, 84, "schema", "done", "done")
    b += node(670, 262, 70, "api", "done", "done")
    b += node(762, 208, 104, "server", "agent a", "active")
    b += node(762, 316, 104, "screen", "agent b", "active")
    b += node(888, 262, 98, "e2e test", "waiting", "wait")
    b += curve(650, 286, 670, 286)
    b += curve(740, 286, 762, 232)
    b += curve(740, 286, 762, 340)
    b += curve(866, 232, 888, 286)
    b += curve(866, 340, 888, 286)
    for x, s in [(566, "one after another"), (762, "side by side"), (888, "then")]:
        b += label(x, 392, s, size=9.5)

    qa = [("Which ones can start now?", "Tusker lists what's ready to start."),
          ("Which can run side by side?", "Tasks that don't wait on each other run at once."),
          ("Is anyone already on server.md?", "Each task shows who has it."),
          ("What counts as done?", "Its checks passed, recorded at a commit."),
          ("What's next when one finishes?", "Tasks waiting on it open up.")]
    for i, (q, a) in enumerate(qa):
        y = 448 + i * 30
        b += t(40, y, "?", size=14, fill=RED, mono=True, weight=600)
        b += t(60, y, q, size=14, fill=MUTED)
        b += t(550, y, "✓", size=14, fill=GREEN, weight=700)
        b += t(572, y, a, size=14, fill=INK)

    b += f'<line x1="40" y1="608" x2="1000" y2="608" stroke="#E6E1DA"/>'
    b += label(40, 642, "Waves chain too")
    chain = [("W-1 · sign-in", "active"), ("W-2 · password reset", "wait"), ("W-3 · settings", "wait")]
    x = 240
    for i, (n, k) in enumerate(chain):
        w = len(n) * 7.6 + 36
        fill, stroke, col = STATUS[k]
        b += f'<rect x="{x}" y="622" width="{w:.0f}" height="32" rx="16" fill="{fill}" stroke="{stroke}" stroke-width="1.2"/>'
        b += t(x + w / 2, 643, n, size=13, weight=600, anchor="middle")
        if i < 2:
            b += line(x + w + 4, 638, x + w + 34, 638, dash=False)
        x += w + 40
    b += t(40, 690, "A bigger feature (an epic) groups several waves.", size=13.5, fill=MUTED)
    return canvas(1040, 716, b, gx=(520,), gy=(130, 424))


def docs():
    b = tab(40, 36, "Docs")
    b += headline(40, 106, "Docs an agent can find its way through")

    b += window(40, 140, 470, 290, "knowledge/auth/sign-in.md")
    fm = [("---", "", FAINT), ("title:", "Sign-in and sessions", MUTED), ("read_when:", "changing sign-in or sign-out", GREEN),
          ("skip_when:", "only touching billing", RED), ("describes:", "src/auth/session.go", BLUE),
          ("last_verified:", "2026-11-30 @ 7ee0489", AMBER), ("---", "", FAINT)]
    b += f'<rect x="41" y="173" width="468" height="178" fill="#FAF9F7"/>'
    for i, (k, v, c) in enumerate(fm):
        y = 198 + i * 22
        b += t(60, y, k, size=13, mono=True, fill=c, weight=500)
        if v:
            b += t(60 + len(k) * 8 + 10, y, v, size=13, mono=True, fill=INK)
    b += t(60, 384, "# Sign-in and sessions", size=15, weight=650)
    b += t(60, 408, "A session lasts 30 days. See [[30-day-sessions]].", size=13.5, fill=MUTED)

    b += window(550, 140, 450, 290, "agent · fix: signed out after 1h", stroke=BLUE)
    rows = [("SKILL.md", 1), ("auth/INDEX.md", 1), ("auth/sign-in.md", 1), ("decisions/30-day-sessions.md", 1),
            ("billing.md", 0), ("release.md", 0), ("+ 40 more pages", 0)]
    for i, (p, read) in enumerate(rows):
        y = 200 + i * 31
        if read:
            b += f'<rect x="562" y="{y - 18}" width="426" height="27" rx="5" fill="{GREEN_BG}"/>'
        b += t(576, y, p, size=13, mono=True, fill=INK if read else FAINT)
        b += label(976, y, "read" if read else "skip", fill=GREEN if read else FAINT, size=10.5, anchor="end")

    b += label(40, 476, "Laid out like a skill")
    x = 240
    for i, n in enumerate(["SKILL.md · front page", "INDEX.md · one per area", "pages, specs, decisions"]):
        w = len(n) * 7.9 + 34
        b += f'<rect x="{x}" y="456" width="{w:.0f}" height="32" rx="16" fill="{CARD}" stroke="{LINE}" stroke-width="1.2"/>'
        b += t(x + w / 2, 477, n, size=13, weight=550, anchor="middle")
        if i < 2:
            b += line(x + w + 4, 472, x + w + 30, 472, dash=False)
        x += w + 36
    b += t(40, 524, "A page whose described code changed after last_verified is flagged as stale.", size=13.5, fill=MUTED)
    return canvas(1040, 552, b, gx=(530,), gy=(124, 444))


def task():
    b = tab(40, 36, "Tasks")
    b += headline(40, 106, "One task, one Markdown file")
    b += window(40, 140, 620, 372, ".tusker/work/tasks/TSK-0042.md")
    b += t(64, 206, "Let people reset a forgotten password", size=19, weight=650, ls=-0.3)
    b += f'<rect x="572" y="188" width="66" height="24" rx="12" fill="{GREEN_BG}" stroke="{GREEN}"/>'
    b += label(605, 204, "ready", fill=GREEN, size=10.5, anchor="middle")
    b += label(64, 246, "Goal")
    b += t(64, 270, "Someone who forgot their password can set a new one", size=14)
    b += t(64, 290, "from a link we email them.", size=14)
    b += label(64, 330, "Finished when")
    b += label(470, 330, "Checked by")
    rows = [("Link works once, expires after 30 min", "test"), ("Reset screen works on phone and laptop", "screenshots"),
            ("Resetting signs out other devices", "test")]
    for i, (a, c) in enumerate(rows):
        y = 340 + i * 32
        b += f'<line x1="64" y1="{y}" x2="636" y2="{y}" stroke="#ECE8E2"/>'
        b += t(64, y + 21, a, size=14)
        b += t(470, y + 21, c, size=13, mono=True, fill=BLUE)
    b += f'<line x1="64" y1="436" x2="636" y2="436" stroke="#ECE8E2"/>'
    b += label(64, 468, "Waits for")
    b += t(180, 468, "Sending email", size=14)
    b += label(290, 468, "done", fill=GREEN, size=10.5)
    b += label(64, 494, "Read first")
    b += t(180, 494, "sign-in.md, decisions/30-day-sessions.md", size=13, mono=True, fill=BLUE)

    notes = [(262, "The goal", ["What you want, in a sentence.", "No code yet."]),
             (378, "The checks", ["One line per thing to verify,", "and how: a test, screenshots,", "a timing, or a decision."]),
             (464, "The order", ["Won't start until this is done."]),
             (494, "The context", ["Pages that matter here."])]
    for y, h, lines in notes:
        b += f'<path d="M662 {y - 5}H700" stroke="#8A857E" stroke-dasharray="3 3"/>'
        b += label(712, y - 1, h, fill=INK, size=10.5)
        if y > 460:
            b += t(818, y - 1, lines[0], size=13.5, fill=MUTED)
        else:
            for j, s in enumerate(lines):
                b += t(712, y + 19 + j * 19, s, size=13.5, fill=MUTED)
    return canvas(1040, 548, b, gx=(680,), gy=(124,))


def finish():
    b = tab(40, 36, "Checks and gates")
    b += headline(40, 106, "“Done” means the checks passed")
    cards = [("agent", "Does the work", ["Reads the task and its", "pages, edits, commits."], BLUE),
             ("checks", "Runs the checks", ["The tests, screenshots or", "timings the task asked for."], None),
             ("tusker done", "Recorded", ["Result saved against", "that commit."], GREEN),
             ("wave", "Next tasks open", ["Anything waiting on this", "one can start now."], None)]
    for i, (wt, title, body, accent) in enumerate(cards):
        x = 40 + i * 245
        b += window(x, 140, 225, 140, wt, stroke=accent or LINE)
        b += t(x + 18, 202, title, size=17, weight=650)
        b += t(x + 18, 230, body[0], size=13.5, fill=MUTED)
        b += t(x + 18, 250, body[1], size=13.5, fill=MUTED)
        if i < 3:
            b += line(x + 227, 212, x + 243, 212, dash=False)
    b += '<path d="M397 282C397 330 152 330 152 288" fill="none" stroke="#8A857E" stroke-width="1.4" stroke-dasharray="4 4" marker-end="url(#arr)"/>'
    b += label(275, 346, "fails → agent reads error → fixes", anchor="middle", size=10.5)
    b += t(1000, 318, "Checks that need an eye, like screenshots,", size=13.5, fill=MUTED, anchor="end")
    b += t(1000, 338, "send the task to review instead.", size=13.5, fill=MUTED, anchor="end")

    b += f'<rect x="40" y="376" width="960" height="92" rx="8" fill="url(#hatchAmber)" stroke="{AMBER}" stroke-dasharray="4 3"/>'
    b += label(62, 404, "Gate", fill=AMBER)
    b += t(62, 430, "Some steps need a person: a login, a password, a payment, deleting something outside the repo.", size=14, fill="#5E3D08")
    b += t(62, 451, "Tusker parks that one task and lists it for you. Everything else keeps going.", size=14, fill="#5E3D08")
    return canvas(1040, 500, b, gy=(124,))


def layers():
    b = tab(40, 36, "What you need")
    b += headline(40, 106, "A small core. Everything else is optional.")
    b += f'<rect x="40" y="140" width="960" height="76" rx="8" fill="url(#hatch)" stroke="{FAINT}" stroke-dasharray="4 3"/>'
    b += label(62, 170, "Optional")
    b += t(62, 196, "Background runner · web page (tusker serve) · Mac app", size=15, fill=MUTED)
    b += label(978, 184, "should shrink as agents improve", anchor="end", size=10.5)
    b += window(40, 232, 960, 76, bar=False, stroke=BLUE, fill=BLUE_BG)
    b += label(62, 262, "For your agents", fill=BLUE)
    b += t(62, 288, "The tusker command and the Tusker skill", size=15)
    b += window(40, 324, 960, 76, bar=False, stroke=GREEN, fill=GREEN_BG)
    b += label(62, 354, "In your repo", fill=GREEN)
    b += t(62, 380, "Markdown files: docs, decisions, tasks, waves, gates", size=15)
    return canvas(1040, 432, b, gy=(124,))


def social():
    icon = base64.b64encode(ICON.read_bytes()).decode()
    b = f'<image x="78" y="96" width="128" height="128" href="data:image/png;base64,{icon}" xlink:href="data:image/png;base64,{icon}"/>'
    b += t(80, 330, "Tusker", size=104, weight=750, ls=-3.5)
    b += t(82, 392, "A to-do list for coding agents", size=31, fill=MUTED, ls=-0.4)
    b += t(82, 432, "that lives in your Git repo.", size=31, fill=MUTED, ls=-0.4)
    b += label(82, 520, "tasks · waves · checks · docs", fill=INK, size=15)
    b += t(82, 556, "github.com/srv1n/tusker", size=15, fill=FAINT, mono=True, ls=0.5)

    b += tab(700, 66, "Claude Code · Codex", size=13)
    b += window(700, 104, 500, 440, "W-1 · sign-in", stroke=BLUE)
    b += node(860, 160, 180, "schema", "done", "done", h=50)
    b += node(860, 250, 180, "api", "done", "done", h=50)
    b += node(730, 340, 200, "server", "agent a", "active", h=50)
    b += node(970, 340, 200, "screen", "agent b", "active", h=50)
    b += node(860, 440, 180, "e2e test", "waiting", "wait", h=50)
    p = lambda d: f'<path d="{d}" fill="none" stroke="#8A857E" stroke-width="1.5" marker-end="url(#arr)"/>'
    b += p("M950 210V246")
    b += p("M950 300C950 320 830 316 830 336")
    b += p("M950 300C950 320 1070 316 1070 336")
    b += p("M830 390C830 410 950 414 950 436")
    b += p("M1070 390C1070 410 950 414 950 436")
    return canvas(1280, 640, b, gx=(60, 660), gy=(60, 580), radius=0)


def render(name, svg, zoom=2):
    (OUT / f"{name}.svg").write_text(svg)
    png = OUT / f"{name}.png"
    subprocess.run(["rsvg-convert", "-z", str(zoom), str(OUT / f"{name}.svg"), "-o", str(png)], check=True)
    subprocess.run(["pngquant", "--force", "--skip-if-larger", "--quality", "70-95", "--output", str(png), str(png)])


if __name__ == "__main__":
    for name, fn in [("overview", overview), ("why", why), ("waves", waves), ("docs", docs),
                     ("task", task), ("finish", finish), ("layers", layers)]:
        render(name, fn())
    render("social-preview", social(), zoom=1)
    print("ok")
