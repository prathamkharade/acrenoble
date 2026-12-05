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
