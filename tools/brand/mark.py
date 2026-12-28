"""Semper's mark and its name (DESIGN 8.1, DECISIONS 399, 400).

The mark is an S drawn as one line, and a dot where the line would end.

The line is the work that goes on, and the dot is what waits for you. In the
name the mark is the S, and the other letters are drawn with the same round
line. All of it comes from numbers, not from a font: the S bends evenly, so it
has no corner at any size.
Standard library only, so its tests run everywhere; draw.py makes the files.
"""

from __future__ import annotations

import math
from typing import NamedTuple

# The app icon's square, from top to bottom. Brighter than the accent (DESIGN 8.3), to stand out in a dark Dock.
TILE = ((0.0, "#8A8FFF"), (0.55, "#5E5AF2"), (1.0, "#3D34CF"))
ON_TILE = "#FFFFFF"

IN_TILE = 544  # the mark's height on the 1024 px macOS icon grid
IN_TAB = 74  # and on the favicon's 100 px square


class Shape(NamedTuple):
    """Its proportions. Angles in degrees, lengths as parts of the line's own height."""

    thick: float  # the line at its middle, where it is thickest
    thin: float  # its part of that in the turns
    ends: float  # and at the two ends
    wide: float  # the S stretched sideways
    lean: float  # and leaning, as the wordmark does
    gap: float  # between the line and the dot, in parts of thick
    spine: float = 12  # the slope of its middle
    turn: float = 227  # how far each half goes round
    ease: float = 0.24  # how soon the bend is full
    open: float = 0.45  # how much of the bend is gone again at the ends


NORMAL = Shape(thick=0.27, thin=0.76, ends=0.84, wide=1.29, lean=12, gap=0.36)
# At 16 to 32 px and in the menu bar: a heavier line, and a wider gap before the dot.
BOLD = Shape(thick=0.326, thin=0.80, ends=0.86, wide=1.36, lean=10, gap=0.42)


class Letters(NamedTuple):
    """The letters after the S, for a mark 100 tall that stands on their line."""

    thick: float = 15.5  # the line; a little lighter than the S's, which is taller
    tall: float = 74  # an e, from top to bottom
    round: float = 27  # half an e's width, to the middle of its line
    arch: float = 36  # from one leg of the m to the next
    arm: float = 28  # how far the r reaches
    down: float = 25  # the p's leg, under the line
    open: float = 0.46  # where the e ends, in its last quarter
    after_s: float = 8  # the space after the S
    space: float = 9.5  # and between the letters


LETTERS = Letters()
PAD = 8  # the empty edge around the name in its file

STEPS = 240  # the line is worked out in this many steps a half
KNOTS = 16  # and each side of it is drawn as this many curves
LEFT = 0.012  # the mark sits this part of its height left of the middle: its dot weighs less than its S


def num(v: float) -> str:
    return ("%.2f" % v).rstrip("0").rstrip(".")


def ease(a: float, b: float, v: float) -> float:
    """From 0 at a to 1 at b, without a corner at either."""
    t = max(0.0, min(1.0, (v - a) / (b - a)))
    return t * t * t * (t * (6 * t - 15) + 10)


def spine(s: Shape) -> list[tuple[float, float]]:
    """The middle of the line, 1 tall, around (0, 0). The upper half is the lower one turned around."""

    def bend(v: float) -> float:
        return ease(-0.02, s.ease, v) * (1 - s.open * ease(0.5, 1, v))

    at = [(i + 0.5) / STEPS for i in range(STEPS)]
    k = math.radians(s.turn) / sum(map(bend, at))
    half, x, y, a = [(0.0, 0.0)], 0.0, 0.0, math.radians(s.spine)
    for v in at:
        step = k * bend(v)
        x, y, a = x + math.cos(a + step / 2), y + math.sin(a + step / 2), a + step
        half.append((x, y))
    tall = 2 * max(p[1] for p in half)
    lean = math.tan(math.radians(s.lean))
    half = [((px * s.wide - py * lean) / tall, py / tall) for px, py in half]
    return [(-px, -py) for px, py in reversed(half)] + half[1:]


class Mark:
    """The mark, height tall, its box centered on (cx, cy). bold: for 16 to 32 px."""

    def __init__(self, height: float, cx: float, cy: float, bold: bool = False):
        s = BOLD if bold else NORMAL
        c = spine(s)
        along = [0.0]
        for p, q in zip(c, c[1:]):
            along.append(along[-1] + math.dist(p, q))

        def half_width(i: int) -> float:
            v = abs(along[i] / along[-1] - 0.5) * 2
            return s.thick / 2 * (1 - (1 - s.thin) * ease(0, 0.62, v) + (s.ends - s.thin) * ease(0.62, 1, v))

        # The dot stands where the line would end, and the line stops a gap before it.
        dot, r = c[-1], s.thick / 2
        stop = max(i for i in range(len(c)) if math.dist(c[i], dot) >= r + s.gap * s.thick + half_width(i))

        def side(i: int, sign: int) -> tuple[float, float]:
            p, q = c[max(i - 1, 0)], c[min(i + 1, len(c) - 1)]
            dx, dy = q[0] - p[0], q[1] - p[1]
            w = sign * half_width(i) / math.hypot(dx, dy)
            return c[i][0] + dy * w, c[i][1] - dx * w

        one, two = ([side(i, sign) for i in range(stop + 1)] for sign in (1, -1))
        xs, ys = [p[0] for p in one + two] + [dot[0] - r], [p[1] for p in one + two]
        scale = height / (max(ys) - min(ys))
        x0 = cx - height * LEFT - (min(xs) + max(xs)) / 2 * scale
        y0 = cy - (min(ys) + max(ys)) / 2 * scale

        def put(p: tuple[float, float]) -> tuple[float, float]:
            return x0 + p[0] * scale, y0 + p[1] * scale

        self.left, self.right = x0 + min(xs) * scale, x0 + max(xs) * scale
        self.top, self.bottom = cy - height / 2, cy + height / 2
        self.dot_x, self.dot_y = put(dot)
        self.dot_r = r * scale
        # How tight its tightest inner turn is: under 0, the side of the line would fold over itself.
        self.tightest = scale * min(_radius(c[i - 3], c[i], c[i + 3]) - half_width(i) for i in range(3, stop - 2))
        one, two = [put(p) for p in one], [put(p) for p in two][::-1]
        start, end = (num(half_width(i) * scale) for i in (0, stop))
        # Along one side, round the end, back along the other, and round the start.
        self.line = (
            f"M{_at(one[0])}{_curves(one)}A{end} {end} 0 0 1 {_at(two[0])}{_curves(two)}A{start} {start} 0 0 1 {_at(one[0])}Z"
        )

    def svg(self, line: str, dot: str, classes: tuple[str, str] = ("", "")) -> str:
        """The line and the dot in their colors; classes name them for a style."""
        c = [f' class="{k}"' if k else "" for k in classes]
        return (
            f'<path{c[0]} d="{self.line}" fill="{line}"/>'
            f'<circle{c[1]} cx="{num(self.dot_x)}" cy="{num(self.dot_y)}" r="{num(self.dot_r)}" fill="{dot}"/>'
        )


def alone(height: float = 100, left: float = 0, top: float = 0, bold: bool = True) -> Mark:
    """The mark with its box's corner at (left, top)."""
    return Mark(height, left - Mark(height, 0, 0, bold).left, top + height / 2, bold)


def _oval(cx: float, cy: float, rx: float, ry: float) -> list[list[tuple[float, float]]]:
    """Four curves around, a bit squarer than an ellipse: from its right over the top and back."""
    q = 0.58
    return [
        [(cx + rx, cy), (cx + rx, cy - ry * q), (cx + rx * q, cy - ry), (cx, cy - ry)],
        [(cx, cy - ry), (cx - rx * q, cy - ry), (cx - rx, cy - ry * q), (cx - rx, cy)],
        [(cx - rx, cy), (cx - rx, cy + ry * q), (cx - rx * q, cy + ry), (cx, cy + ry)],
        [(cx, cy + ry), (cx + rx * q, cy + ry), (cx + rx, cy + ry * q), (cx + rx, cy)],
    ]


def _part(curve: list[tuple[float, float]], t: float) -> list[tuple[float, float]]:
    """The first part of a curve, up to t."""
    out, row = [curve[0]], curve
    while len(row) > 1:
        row = [(a[0] + (b[0] - a[0]) * t, a[1] + (b[1] - a[1]) * t) for a, b in zip(row, row[1:])]
        out.append(row[0])
    return out


def _c(curve: list[tuple[float, float]]) -> str:
    return "C" + " ".join(map(_at, curve[1:]))


def name() -> tuple[float, float, "Name"]:
    """Semper, its S the mark 100 tall, with PAD around: the width, the height and the drawing."""
    n = Name()
    return n.right + PAD, PAD + 100 + LETTERS.down + PAD, n


class Name:
    """The S, which is the mark, and the lines of the letters after it. boxes: each letter's left and right edge."""

    def __init__(self) -> None:
        v = LETTERS
        self.s = alone(100, PAD, PAD, bold=False)
        self.boxes = [(self.s.left, self.s.right)]
        bottom, half = PAD + 100 - v.thick / 2, v.thick / 2
        top = PAD + 100 - v.tall + half
        middle, up = (top + bottom) / 2, (bottom - top) / 2
        lines: list[str] = []

        def stem(x: float, end: float = bottom) -> str:
            return f"M{_at((x, top))}V{num(end)}"

        def bow(x: float, width: float) -> str:
            """Out of a stem at x and over: the first half of an arch."""
            return f"M{_at((x, middle))}" + _c([(x, middle), (x, top + up * 0.42), (x + width * 0.2, top), (x + width * 0.52, top)])

        def e(x: float) -> float:
            around = _oval(x + v.round, middle, v.round, up)
            lines.append(f"M{_at((x + 1, middle))}H{num(x + 2 * v.round)}" + "".join(map(_c, around[:3])) + _c(_part(around[3], v.open)))
            return x + 2 * v.round

        def m(x: float) -> float:
            line = stem(x)
            for a in (x, x + v.arch):
                b = a + v.arch
                over = [(a + v.arch * 0.52, top), (a + v.arch * 0.82, top), (b, top + up * 0.34), (b, top + up * 0.84)]
                line += bow(a, v.arch) + _c(over) + f"V{num(bottom)}"
            lines.append(line)
            return x + 2 * v.arch

        def p(x: float) -> float:
            around = _oval(x + v.round, middle, v.round, up)
            lines.append(stem(x, bottom + v.down) + f"M{_at(around[0][0])}" + "".join(map(_c, around)) + "Z")
            return x + 2 * v.round

        def r(x: float) -> float:
            w = v.arm
            lines.append(stem(x) + bow(x, w * 1.38) + _c([(x + w * 0.72, top), (x + w * 0.82, top), (x + w * 0.92, top + 0.6), (x + w, top + 2.6)]))
            return x + w

        x = self.s.right + v.after_s
        for letter in (e, m, p, e, r):
            end = letter(x + half) + half
            self.boxes.append((x, end))
            x = end + v.space
        self.right = self.boxes[-1][1]
        self.lines = "".join(lines)

    def svg(self, color: str) -> str:
        return self.s.svg(color, color) + (
            f'<path d="{self.lines}" fill="none" stroke="{color}" stroke-width="{num(LETTERS.thick)}" stroke-linecap="round" stroke-linejoin="round"/>'
        )


def _at(p: tuple[float, float]) -> str:
    return f"{num(p[0])} {num(p[1])}"


def _radius(a: tuple[float, float], b: tuple[float, float], c: tuple[float, float]) -> float:
    """Of the circle through three points."""
    area = abs((b[0] - a[0]) * (c[1] - a[1]) - (c[0] - a[0]) * (b[1] - a[1])) / 2
    return math.dist(a, b) * math.dist(b, c) * math.dist(a, c) / (4 * area) if area > 1e-12 else math.inf


def _curves(pts: list[tuple[float, float]]) -> str:
    """Cubic curves through some of the points, in the direction the points have there."""
    n = len(pts) - 1
    at = [round(i * n / KNOTS) for i in range(KNOTS + 1)]

    def way(i: int) -> tuple[float, float]:
        a, b = max(i - 1, 0), min(i + 1, n)
        return (pts[b][0] - pts[a][0]) / (b - a), (pts[b][1] - pts[a][1]) / (b - a)

    out = []
    for i, j in zip(at, at[1:]):
        (ax, ay), (bx, by), third = way(i), way(j), (j - i) / 3
        p, q = pts[i], pts[j]
        out.append(f"C{_at((p[0] + ax * third, p[1] + ay * third))} {_at((q[0] - bx * third, q[1] - by * third))} {_at(q)}")
    return "".join(out)


def squircle(c: float, half: float, n: float = 5, points: int = 240) -> str:
    """The rounded square of macOS icons: a superellipse, its corners flowing into the sides."""
    out = []
    for i in range(points):
        t = 2 * math.pi * i / points
        x, y = (math.copysign(abs(f(t)) ** (2 / n), f(t)) for f in (math.cos, math.sin))
        out.append(f"{num(c + half * x)} {num(c + half * y)}")
    return "M" + "L".join(out) + "Z"


def tile_at(down: float) -> str:
    """The square's color, down from 0 at its top to 1 at its bottom."""
    down = max(0.0, min(1.0, down))
    for (a, ca), (b, cb) in zip(TILE, TILE[1:]):
        if down <= b:
            t = (down - a) / (b - a)
            return "#" + "".join(f"{round(int(ca[i : i + 2], 16) * (1 - t) + int(cb[i : i + 2], 16) * t):02X}" for i in (1, 3, 5))
    return TILE[-1][1]


def shade(name: str = "tile") -> str:
    """The square's color, lighter at the top."""
    stops = "".join(f'<stop offset="{num(at)}" stop-color="{color}"/>' for at, color in TILE)
    return f'<defs><linearGradient id="{name}" x1="0" y1="0" x2="0" y2="1">{stops}</linearGradient></defs>'
