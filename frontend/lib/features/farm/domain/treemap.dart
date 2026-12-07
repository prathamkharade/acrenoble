import 'dart:math' as math;
import 'dart:ui';

/// Squarified treemap (Bruls et al.): places [weights] inside [bounds] with cells
/// as close to square as possible. Used when the owner has not drawn a map yet
/// (RULES §7): blocks → fields → plots are laid out by area. Returns one rect per
/// weight, in input order. Non-positive weights count as the average weight.
List<Rect> squarify(List<double> weights, Rect bounds, {double gap = 0}) {
  if (weights.isEmpty) return const [];
  final positive = weights.where((w) => w > 0).toList();
  final avg = positive.isEmpty ? 1.0 : positive.reduce((a, b) => a + b) / positive.length;
  final w = [for (final x in weights) x > 0 ? x : avg];
  final total = w.reduce((a, b) => a + b);
  final area = bounds.width * bounds.height;
  final order = List<int>.generate(w.length, (i) => i)..sort((a, b) => w[b].compareTo(w[a]));
  final scaled = [for (final i in order) w[i] / total * area];
  final out = List<Rect>.filled(w.length, Rect.zero);

  var rect = bounds;
  var start = 0;
  while (start < scaled.length) {
    final side = math.min(rect.width, rect.height);
    var end = start + 1;
    var best = _worst(scaled.sublist(start, end), side);
    while (end < scaled.length) {
      final next = _worst(scaled.sublist(start, end + 1), side);
      if (next > best) break;
      best = next;
      end++;
    }
    final row = scaled.sublist(start, end);
    final rowSum = row.reduce((a, b) => a + b);
    if (rect.width >= rect.height) {
      final colW = side == 0 ? 0.0 : rowSum / rect.height;
      var y = rect.top;
      for (var k = 0; k < row.length; k++) {
        final h = rowSum == 0 ? 0.0 : row[k] / rowSum * rect.height;
        out[order[start + k]] = Rect.fromLTWH(rect.left, y, colW, h).deflate(gap / 2);
        y += h;
      }
      rect = Rect.fromLTRB(rect.left + colW, rect.top, rect.right, rect.bottom);
    } else {
      final rowH = side == 0 ? 0.0 : rowSum / rect.width;
      var x = rect.left;
      for (var k = 0; k < row.length; k++) {
        final wd = rowSum == 0 ? 0.0 : row[k] / rowSum * rect.width;
        out[order[start + k]] = Rect.fromLTWH(x, rect.top, wd, rowH).deflate(gap / 2);
        x += wd;
      }
      rect = Rect.fromLTRB(rect.left, rect.top + rowH, rect.right, rect.bottom);
    }
    start = end;
  }
  return out;
}

double _worst(List<double> row, double side) {
  final s = row.reduce((a, b) => a + b);
  final mx = row.reduce(math.max), mn = row.reduce(math.min);
  if (s == 0 || mn == 0 || side == 0) return double.infinity;
  final s2 = s * s, w2 = side * side;
  return math.max(w2 * mx / s2, s2 / (w2 * mn));
}

/// Polygon helpers for schematic shapes ([[x,y],…] in canvas units).
List<Offset> rectPoly(Rect r) => [r.topLeft, r.topRight, r.bottomRight, r.bottomLeft];

Rect polyBounds(List<Offset> pts) {
  var l = double.infinity, t = double.infinity, r = -double.infinity, b = -double.infinity;
  for (final p in pts) {
    l = math.min(l, p.dx);
    t = math.min(t, p.dy);
    r = math.max(r, p.dx);
    b = math.max(b, p.dy);
  }
  return Rect.fromLTRB(l, t, r, b);
}

/// Ray-casting point-in-polygon. One point = a point feature: hit within [radius].
bool polyContains(List<Offset> pts, Offset p, {double radius = 12}) {
  if (pts.length == 1) return (pts.first - p).distance <= radius;
  if (pts.length == 2) return polyBounds(pts).inflate(radius).contains(p);
  var inside = false;
  for (var i = 0, j = pts.length - 1; i < pts.length; j = i++) {
    final a = pts[i], b = pts[j];
    if ((a.dy > p.dy) != (b.dy > p.dy) && p.dx < (b.dx - a.dx) * (p.dy - a.dy) / (b.dy - a.dy) + a.dx) inside = !inside;
  }
  return inside;
}

/// Snaps to the canvas grid (RULES §7: shapes are polygons snapped to a grid).
Offset snap(Offset p, double grid) => grid <= 0 ? p : Offset((p.dx / grid).roundToDouble() * grid, (p.dy / grid).roundToDouble() * grid);

// ---- shape editing (M10c-B6, TODO 14): add / remove a vertex, free-hand outline.

/// Inserts a vertex at [p] on the edge of [pts] nearest to it (closed polygon). Returns null when [p] is
/// farther than [tol] from every edge.
List<Offset>? insertVertex(List<Offset> pts, Offset p, double tol) {
  if (pts.length < 2) return null;
  var best = -1;
  var bestD = double.infinity;
  for (var i = 0; i < pts.length; i++) {
    final d = _segDistance(p, pts[i], pts[(i + 1) % pts.length]);
    if (d < bestD) {
      bestD = d;
      best = i;
    }
  }
  if (bestD > tol) return null;
  return [...pts]..insert(best + 1, p);
}

/// Removes the vertex within [tol] of [p]. A polygon keeps at least 3 vertices (null = nothing removed).
List<Offset>? removeVertex(List<Offset> pts, Offset p, double tol) {
  if (pts.length <= 3) return null;
  for (var i = 0; i < pts.length; i++) {
    if ((pts[i] - p).distance <= tol) return [...pts]..removeAt(i);
  }
  return null;
}

/// A finger stroke as a polygon: drops points closer than [minGap] to the last kept one, then
/// Douglas–Peucker with [tol]. Null when fewer than 3 points are left or the outline has no area.
List<Offset>? strokeToPolygon(List<Offset> stroke, double minGap, double tol) {
  final kept = <Offset>[];
  for (final p in stroke) {
    if (kept.isEmpty || (p - kept.last).distance >= minGap) kept.add(p);
  }
  if (kept.length < 3) return null;
  final keep = List<bool>.filled(kept.length, false)
    ..[0] = true
    ..[kept.length - 1] = true;
  void dp(int a, int b) {
    var idx = -1;
    var maxD = tol;
    for (var i = a + 1; i < b; i++) {
      final d = _segDistance(kept[i], kept[a], kept[b]);
      if (d > maxD) {
        maxD = d;
        idx = i;
      }
    }
    if (idx >= 0) {
      keep[idx] = true;
      dp(a, idx);
      dp(idx, b);
    }
  }

  dp(0, kept.length - 1);
  final out = [for (var i = 0; i < kept.length; i++) if (keep[i]) kept[i]];
  if (out.length >= 4 && (out.first - out.last).distance < minGap) out.removeLast(); // closed by the user
  if (out.length < 3) return null;
  var area = 0.0;
  for (var i = 0; i < out.length; i++) {
    final a = out[i], b = out[(i + 1) % out.length];
    area += a.dx * b.dy - b.dx * a.dy;
  }
  return area.abs() / 2 < minGap * minGap ? null : out;
}

double _segDistance(Offset p, Offset a, Offset b) {
  final ab = b - a;
  final len2 = ab.dx * ab.dx + ab.dy * ab.dy;
  if (len2 == 0) return (p - a).distance;
  var t = ((p.dx - a.dx) * ab.dx + (p.dy - a.dy) * ab.dy) / len2;
  t = t < 0 ? 0 : (t > 1 ? 1 : t);
  return (p - (a + ab * t)).distance;
}
