import 'package:flutter/services.dart' show rootBundle;
import 'package:pdf/pdf.dart';
import 'package:pdf/widgets.dart' as pw;

/// Label size for crates and bags: 100 × 70 mm, the common thermal/sticker label size (A4 printers print it at
/// the top-left of the page; the system print dialog can scale it).
const lotLabelFormat = PdfPageFormat(100 * PdfPageFormat.mm, 70 * PdfPageFormat.mm, marginAll: 4 * PdfPageFormat.mm);

/// The lot label as a one-page PDF (M10c-B11): a QR code of the lot code (scan in the app → the lot), the code
/// large, then crop, date, grade and quantity. Text uses the bundled Noto Sans fonts so Hindi crop names print.
/// [fonts] is for tests (no asset bundle); null = load the app's fonts.
Future<List<int>> lotLabelPdf(Map<String, dynamic> lot, {String qtyText = '', List<pw.Font>? fonts}) async {
  final f =
      fonts ??
      [
        pw.Font.ttf(await rootBundle.load('assets/fonts/NotoSans-Bold.ttf')),
        pw.Font.ttf(await rootBundle.load('assets/fonts/NotoSans-Regular.ttf')),
        pw.Font.ttf(await rootBundle.load('assets/fonts/NotoSansDevanagari-Regular.ttf')),
      ];
  final bold = f.first, regular = f.length > 1 ? f[1] : f.first;
  final fallback = f.length > 2 ? [f[2]] : <pw.Font>[];
  final code = '${lot['code'] ?? ''}';
  final details = [
    lot['date'],
    if (lot['grade_code'] != null) '${lot['grade_code']}'.toUpperCase(),
    if (qtyText.isNotEmpty) qtyText,
  ].where((x) => x != null && '$x'.isNotEmpty).join(' · ');
  final doc = pw.Document(title: 'Lot $code');
  doc.addPage(
    pw.Page(
      pageFormat: lotLabelFormat,
      theme: pw.ThemeData.withFont(base: regular, bold: bold, fontFallback: fallback),
      build: (_) => pw.Row(
        crossAxisAlignment: pw.CrossAxisAlignment.center,
        children: [
          pw.BarcodeWidget(
            barcode: pw.Barcode.qrCode(errorCorrectLevel: pw.BarcodeQRCorrectionLevel.medium),
            data: code,
            drawText: false,
            width: 52 * PdfPageFormat.mm,
            height: 52 * PdfPageFormat.mm,
          ),
          pw.SizedBox(width: 4 * PdfPageFormat.mm),
          pw.Expanded(
            child: pw.Column(
              mainAxisAlignment: pw.MainAxisAlignment.center,
              crossAxisAlignment: pw.CrossAxisAlignment.start,
              children: [
                pw.FittedBox(
                  child: pw.Text(code, style: pw.TextStyle(font: bold, fontSize: 22)),
                ),
                if (lot['crop_name'] != null)
                  pw.Padding(
                    padding: const pw.EdgeInsets.only(top: 4),
                    child: pw.Text(
                      '${lot['crop_name']}',
                      style: pw.TextStyle(font: regular, fontSize: 12, fontFallback: fallback),
                    ),
                  ),
                if (details.isNotEmpty)
                  pw.Padding(
                    padding: const pw.EdgeInsets.only(top: 4),
                    child: pw.Text(
                      details,
                      style: pw.TextStyle(font: regular, fontSize: 10, fontFallback: fallback),
                    ),
                  ),
              ],
            ),
          ),
        ],
      ),
    ),
  );
  return doc.save();
}
