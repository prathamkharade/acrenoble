import 'dart:math' as math;
import 'dart:typed_data';
import 'dart:ui' as ui;

import 'package:material_ui/material_ui.dart';

import '../domain/plot_grid.dart';

/// What the cell colour means. Each mode has a legend, and statuses are also
/// drawn as shapes (cross = dead, dot = sick, ring = vacant, slash = blocked),
/// so nothing relies on colour alone (RULES §7).
enum ColourBy { status, health, variety, flag, yieldKg, lastActivity }

/// Legend entry: colour + the shape drawn for it.
typedef LegendItem = ({Color colour, String label, String mark});

class GridPalette {
  GridPalette(this.scheme);
  final ColorScheme scheme;

  static const _health = [Color(0xFFB3261E), Color(0xFFE8710A), Color(0xFFF9AB00), Color(0xFF7CB342), Color(0xFF2E7D32)];
  static const _varieties = [
    Color(0xFF2E7D32),
    Color(0xFF1565C0),
    Color(0xFF6A1B9A),
    Color(0xFFEF6C00),
    Color(0xFF00838F),
    Color(0xFFAD1457),
    Color(0xFF558B2F),
    Color(0xFF4E342E),
  ];

  Color get vacant => scheme.surfaceContainerHighest;
  Color get blocked => scheme.outline;
  Color get unknown => scheme.outlineVariant;

  /// Colour bucket for plant i (index into [colours]).
  int bucket(PackedGrid g, int i, ColourBy by) {
    if (g.kind[i] == PackedGrid.kVacant) return 0;
    if (g.kind[i] == PackedGrid.kBlocked) return 1;
    switch (by) {
      case ColourBy.status:
        return 3 + g.status[i]; // alive, sick, dead
      case ColourBy.health:
        final h = g.health[i];
        return h < 0 ? 2 : 3 + h;
      case ColourBy.variety:
        final v = g.variety[i];
        return v < 0 ? 2 : 3 + v % _varieties.length;
      case ColourBy.flag:
        return g.flagged.contains(i) ? 4 : 3;
      case ColourBy.yieldKg:
        final b = g.yieldBucket(i);
        return b < 0 ? 2 : 3 + b;
      case ColourBy.lastActivity:
        final b = g.recentBucket(i);
        return b < 0 ? 2 : 3 + b;
    }
  }

  List<Color> colours(ColourBy by) => [
    vacant,
    blocked,
    unknown,
    ...switch (by) {
      ColourBy.status => [const Color(0xFF2E7D32), const Color(0xFFF9AB00), const Color(0xFFB3261E)],
      ColourBy.health || ColourBy.yieldKg || ColourBy.lastActivity => _health,
      ColourBy.variety => _varieties,
      ColourBy.flag => [const Color(0xFF7CB342), const Color(0xFFE8710A)],
    },
  ];
}

/// Paints one plot. Only cells inside [viewport] (grid units) are visited; below
/// 4 px per cell it switches to a heat map of k×k bins; labels appear from 12 px.
class PlotGridPainter extends CustomPainter {
  PlotGridPainter({
    required this.grid,
    required this.selected,
    required this.colourBy,
    required this.palette,
    required this.cell,
    required this.transform,
    required this.viewportSize,
    required this.tick,
    this.dragRect,
    this.labelStyle,
  }) : super(repaint: transform);

  final PackedGrid grid;
  final Set<int> selected;
  final ColourBy colourBy;
  final GridPalette palette;
  final double cell; // logical px per grid unit before zoom
  final ValueNotifier<Matrix4> transform;
  final Size viewportSize;
  final int tick;
  final Rect? dragRect; // grid units
  final TextStyle? labelStyle;

  /// Visible area in grid units from the InteractiveViewer transform.
  Rect visibleRect() {
    final m = transform.value;
    final scale = m.getMaxScaleOnAxis();
    final tx = m.storage[12], ty = m.storage[13];
    final left = -tx / scale / cell, top = -ty / scale / cell;
    return Rect.fromLTWH(left, top, viewportSize.width / scale / cell, viewportSize.height / scale / cell).inflate(1);
  }

  @override
  void paint(Canvas canvas, Size size) {
    final scale = transform.value.getMaxScaleOnAxis();
    final px = cell * scale; // on-screen pixels per cell
    final vis = visibleRect();
    final r0 = math.max(1, vis.top.floor() + 1), r1 = math.min(grid.rows, vis.bottom.ceil() + 1);
    final colours = palette.colours(colourBy);
    final batches = List<List<double>>.generate(colours.length, (_) => <double>[]);

    if (px < 4) {
      // Heat-map level of detail: one square per k×k bin, coloured by the worst bucket.
      final k = math.max(1, (4 / px).ceil());
      for (var r = r0 - (r0 - 1) % k; r <= r1; r += k) {
        final c0 = math.max(1, vis.left.floor() + 1), c1 = math.min(grid.maxPos, vis.right.ceil() + 1);
        for (var p = c0 - (c0 - 1) % k; p <= c1; p += k) {
          var worst = -1;
          for (var dr = 0; dr < k && r + dr <= grid.rows; dr++) {
            for (var dp = 0; dp < k; dp++) {
              final i = grid.indexAt(r + dr, p + dp);
              if (i >= 0) worst = math.max(worst, palette.bucket(grid, i, colourBy));
            }
          }
          if (worst >= 0) batches[worst].addAll([(p - 1 + k / 2) * cell, (r - 1 + k / 2) * cell]);
        }
      }
      _drawBatches(canvas, colours, batches, cell * k);
      _drawSelection(canvas, vis, r0, r1, solid: true);
      _drawDrag(canvas);
      return;
    }

    final marks = <double>[], dots = <double>[], rings = <double>[], slashes = <double>[];
    final h = cell / 2, q = cell * 0.22;
    for (var r = r0; r <= r1; r++) {
      final start = grid.rowStart[r], end = grid.rowStart[r + 1];
      if (start == end) continue;
      // positions in a row are sorted: binary-search the first visible one
      final firstPos = math.max(1, vis.left.floor());
      var lo = start, hi = end;
      while (lo < hi) {
        final mid = (lo + hi) >> 1;
        if (grid.pos[mid] < firstPos) {
          lo = mid + 1;
        } else {
          hi = mid;
        }
      }
      for (var i = lo; i < end; i++) {
        final o = grid.cellOrigin(r, grid.pos[i]);
        if (o.dx > vis.right) break;
        final cx = (o.dx + 0.5) * cell, cy = (o.dy + 0.5) * cell;
        batches[palette.bucket(grid, i, colourBy)].addAll([cx, cy]);
        if (px >= 8) {
          if (grid.kind[i] == PackedGrid.kVacant) {
            rings.addAll([cx, cy]);
          } else if (grid.kind[i] == PackedGrid.kBlocked) {
            slashes.addAll([cx - q, cy + q, cx + q, cy - q]);
          } else if (grid.status[i] == PackedGrid.sDead) {
            marks.addAll([cx - q, cy - q, cx + q, cy + q, cx - q, cy + q, cx + q, cy - q]);
          } else if (grid.status[i] == PackedGrid.sSick) {
            dots.addAll([cx, cy]);
          }
        }
      }
    }
    _drawBatches(canvas, colours, batches, cell * 0.86);
    final ink = Paint()
      ..color = palette.scheme.onSurface
      ..strokeWidth = cell * 0.08
      ..strokeCap = StrokeCap.round;
    canvas.drawRawPoints(ui.PointMode.lines, Float32List.fromList(marks), ink);
    canvas.drawRawPoints(ui.PointMode.lines, Float32List.fromList(slashes), ink);
    canvas.drawRawPoints(ui.PointMode.points, Float32List.fromList(dots), ink..strokeWidth = cell * 0.22);
    final ringPaint = Paint()
      ..style = PaintingStyle.stroke
      ..strokeWidth = cell * 0.06
      ..color = palette.scheme.outline;
    for (var j = 0; j < rings.length; j += 2) {
      canvas.drawCircle(Offset(rings[j], rings[j + 1]), h * 0.55, ringPaint);
    }
    _drawSelection(canvas, vis, r0, r1);
    if (px >= 12 && labelStyle != null) _drawLabels(canvas, vis, r0, r1, px);
    _drawDrag(canvas);
  }

  void _drawBatches(Canvas canvas, List<Color> colours, List<List<double>> batches, double side) {
    final paint = Paint()
      ..strokeCap = StrokeCap.square
      ..strokeWidth = side;
    for (var b = 0; b < batches.length; b++) {
      if (batches[b].isEmpty) continue;
      canvas.drawRawPoints(ui.PointMode.points, Float32List.fromList(batches[b]), paint..color = colours[b]);
    }
  }

  void _drawSelection(Canvas canvas, Rect vis, int r0, int r1, {bool solid = false}) {
    if (selected.isEmpty) return;
    final paint = Paint()
      ..style = solid ? PaintingStyle.fill : PaintingStyle.stroke
      ..strokeWidth = cell * 0.12
      ..color = solid ? palette.scheme.primary.withValues(alpha: 0.6) : palette.scheme.primary;
    for (final i in selected) {
      final r = grid.row[i];
      if (r < r0 || r > r1) continue;
      final o = grid.cellOrigin(r, grid.pos[i]);
      if (o.dx > vis.right || o.dx + 1 < vis.left) continue;
      canvas.drawRect(Rect.fromLTWH(o.dx * cell, o.dy * cell, cell, cell).deflate(cell * 0.04), paint);
    }
  }

  void _drawLabels(Canvas canvas, Rect vis, int r0, int r1, double px) {
    final style = labelStyle!.copyWith(fontSize: cell * 0.28, color: palette.scheme.onPrimary);
    for (var r = r0; r <= r1; r++) {
      for (var i = grid.rowStart[r]; i < grid.rowStart[r + 1]; i++) {
        final o = grid.cellOrigin(r, grid.pos[i]);
        if (o.dx + 1 < vis.left) continue;
        if (o.dx > vis.right) break;
        if (grid.kind[i] != PackedGrid.kTree) continue;
        final tp = TextPainter(
          text: TextSpan(text: '${grid.pos[i]}', style: style),
          textDirection: TextDirection.ltr,
        )..layout();
        tp.paint(canvas, Offset((o.dx + 0.5) * cell - tp.width / 2, (o.dy + 0.92) * cell - tp.height));
      }
    }
  }

  void _drawDrag(Canvas canvas) {
    if (dragRect == null) return;
    final r = Rect.fromLTRB(dragRect!.left * cell, dragRect!.top * cell, dragRect!.right * cell, dragRect!.bottom * cell);
    canvas.drawRect(r, Paint()..color = palette.scheme.primary.withValues(alpha: 0.15));
    canvas.drawRect(
      r,
      Paint()
        ..style = PaintingStyle.stroke
        ..color = palette.scheme.primary,
    );
  }

  @override
  bool shouldRepaint(PlotGridPainter old) =>
      old.grid != grid ||
      old.selected != selected ||
      old.colourBy != colourBy ||
      old.tick != tick ||
      old.dragRect != dragRect ||
      old.viewportSize != viewportSize ||
      old.palette.scheme != palette.scheme;
}
