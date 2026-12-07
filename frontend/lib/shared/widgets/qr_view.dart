import 'package:material_ui/material_ui.dart';
import 'package:qr/qr.dart';

/// A QR code for [data] (error correction M), drawn in the theme's text colour on the surface,
/// with the 4-module quiet zone scanners need. Square; scales to the space it gets.
class QrView extends StatelessWidget {
  const QrView({super.key, required this.data, this.size = 160});
  final String data;
  final double size;

  @override
  Widget build(BuildContext context) {
    final cs = Theme.of(context).colorScheme;
    final image = QrImage(QrCode(payload: QrPayload.fromString(data), errorCorrectLevel: QrErrorCorrectLevel.medium));
    return Semantics(
      label: data,
      image: true,
      child: Container(
        color: cs.surface,
        width: size,
        height: size,
        child: CustomPaint(painter: _QrPainter(image, cs.onSurface)),
      ),
    );
  }
}

class _QrPainter extends CustomPainter {
  _QrPainter(this.image, this.color);
  final QrImage image;
  final Color color;

  @override
  void paint(Canvas canvas, Size size) {
    const quiet = 4;
    final n = image.moduleCount;
    final cell = size.shortestSide / (n + 2 * quiet);
    final paint = Paint()
      ..color = color
      ..isAntiAlias = false;
    for (var y = 0; y < n; y++) {
      for (var x = 0; x < n; x++) {
        if (image.isDark(y, x)) {
          canvas.drawRect(Rect.fromLTWH((x + quiet) * cell, (y + quiet) * cell, cell + 0.5, cell + 0.5), paint);
        }
      }
    }
  }

  @override
  bool shouldRepaint(_QrPainter old) => old.image != image || old.color != color;
}
