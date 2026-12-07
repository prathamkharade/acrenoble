import 'dart:math' as math;

import 'package:material_ui/material_ui.dart';

import '../../app/theme/app_theme.dart';

/// One point of a [MiniChart]: a bucket label ("2026-12-01") and its value (null = no data).
class ChartPoint {
  const ChartPoint(this.label, this.value, {this.low, this.high});
  final String label;
  final num? value;

  /// Optional min/max band drawn behind a line (level meters).
  final num? low, high;
}

/// A dependency-free chart: bars (use per bucket, e.g. kWh a day) or a line with a min–max band (levels, e.g.
/// soil moisture). Draws first/last labels and the top value; [compare] draws a second series (last year) as a
/// thin outline. Semantics read out every point for screen readers.
class MiniChart extends StatelessWidget {
  const MiniChart({super.key, required this.points, this.bars = true, this.compare, this.unit = '', this.height = 160});

  final List<ChartPoint> points;
  final List<ChartPoint>? compare;
  final bool bars;
  final String unit;
  final double height;

  static String fmt(num? n) =>
      n == null ? '–' : (n == n.roundToDouble() && n.abs() < 1e12 ? n.toInt().toString() : n.toStringAsFixed(1));

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final text = Theme.of(context).textTheme.labelSmall;
    final label = points.map((p) => '${p.label}: ${fmt(p.value)} $unit').join(', ');
    return Semantics(
      label: label,
      child: ExcludeSemantics(
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            SizedBox(
              height: height,
              child: CustomPaint(
                painter: _ChartPainter(
                  points,
                  compare,
                  bars,
                  scheme.primary,
                  scheme.primary.withValues(alpha: 0.18),
                  scheme.outline,
                  scheme.onSurfaceVariant,
                  text,
                  unit,
                ),
              ),
            ),
            if (points.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(top: Tokens.xs),
                child: Row(
                  children: [
                    Expanded(child: Text(points.first.label, style: text, overflow: TextOverflow.ellipsis)),
                    if (points.length > 1)
                      Expanded(
                        child: Text(points.last.label, style: text, textAlign: TextAlign.end, overflow: TextOverflow.ellipsis),
                      ),
                  ],
                ),
              ),
          ],
        ),
      ),
    );
  }
}

class _ChartPainter extends CustomPainter {
  _ChartPainter(this.p, this.cmp, this.bars, this.color, this.band, this.grid, this.ink, this.style, this.unit);
  final List<ChartPoint> p;
  final List<ChartPoint>? cmp;
  final bool bars;
  final Color color, band, grid, ink;
  final TextStyle? style;
  final String unit;

  @override
  void paint(Canvas canvas, Size size) {
    if (p.isEmpty) return;
    final all = [
      for (final x in [...p, ...?cmp]) ...[x.value, x.low, x.high],
    ].whereType<num>();
    if (all.isEmpty) return;
    var hi = all.reduce(math.max).toDouble(), lo = all.reduce(math.min).toDouble();
    if (bars) lo = math.min(0, lo);
    if (hi == lo) hi = lo + 1;
    const top = 14.0;
    final h = size.height - top;
    double y(num v) => top + h - (v - lo) / (hi - lo) * h;
    final n = p.length;
    final step = size.width / n;
    final gridPaint = Paint()
      ..color = grid.withValues(alpha: 0.4)
      ..strokeWidth = 1;
    canvas.drawLine(Offset(0, y(lo)), Offset(size.width, y(lo)), gridPaint);
    canvas.drawLine(const Offset(0, top), Offset(size.width, top), gridPaint..color = grid.withValues(alpha: 0.2));
    final tp = TextPainter(
      text: TextSpan(text: '${MiniChart.fmt(hi)} $unit', style: style?.copyWith(color: ink)),
      textDirection: TextDirection.ltr,
    )..layout(maxWidth: size.width);
    tp.paint(canvas, Offset.zero);

    if (bars) {
      final fill = Paint()..color = color;
      final outline = Paint()
        ..color = ink
        ..style = PaintingStyle.stroke
        ..strokeWidth = 1;
      final w = math.max(1.0, step * 0.7);
      for (var i = 0; i < n; i++) {
        final v = p[i].value;
        final x = i * step + (step - w) / 2;
        if (v != null) canvas.drawRect(Rect.fromLTRB(x, math.min(y(v), y(0)), x + w, math.max(y(v), y(0))), fill);
        final c = cmp != null && i < cmp!.length ? cmp![i].value : null;
        if (c != null) canvas.drawRect(Rect.fromLTRB(x, math.min(y(c), y(0)), x + w, math.max(y(c), y(0))), outline);
      }
      return;
    }
    double cx(int i) => n == 1 ? size.width / 2 : i * size.width / (n - 1);
    final bandPath = Path();
    final lows = <Offset>[];
    for (var i = 0; i < n; i++) {
      if (p[i].low != null && p[i].high != null) {
        final o = Offset(cx(i), y(p[i].high!));
        lows.isEmpty ? bandPath.moveTo(o.dx, o.dy) : bandPath.lineTo(o.dx, o.dy);
        lows.add(Offset(cx(i), y(p[i].low!)));
      }
    }
    if (lows.length > 1) {
      for (final o in lows.reversed) {
        bandPath.lineTo(o.dx, o.dy);
      }
      bandPath.close();
      canvas.drawPath(bandPath, Paint()..color = band);
    }
    void line(List<ChartPoint> s, Paint paint) {
      final path = Path();
      var started = false;
      for (var i = 0; i < s.length && i < n; i++) {
        final v = s[i].value;
        if (v == null) {
          started = false;
          continue;
        }
        started ? path.lineTo(cx(i), y(v)) : path.moveTo(cx(i), y(v));
        started = true;
        if (s == p) canvas.drawCircle(Offset(cx(i), y(v)), 2.5, Paint()..color = color);
      }
      canvas.drawPath(path, paint);
    }

    if (cmp != null) {
      line(
        cmp!,
        Paint()
          ..color = ink
          ..style = PaintingStyle.stroke
          ..strokeWidth = 1,
      );
    }
    line(
      p,
      Paint()
        ..color = color
        ..style = PaintingStyle.stroke
        ..strokeWidth = 2,
    );
  }

  @override
  bool shouldRepaint(_ChartPainter old) => old.p != p || old.cmp != cmp || old.color != color;
}
