import 'package:flutter/services.dart' show rootBundle;
import 'package:pdf/pdf.dart';
import 'package:pdf/widgets.dart' as pw;

/// Labels for the purchase-order PDF, in the user's language.
class PoLabels {
  const PoLabels({
    required this.title,
    required this.poNo,
    required this.date,
    required this.to,
    required this.deliverBy,
    required this.item,
    required this.qty,
    required this.rate,
    required this.tax,
    required this.freight,
    required this.amount,
    required this.total,
    required this.terms,
  });
  final String title, poNo, date, to, deliverBy, item, qty, rate, tax, freight, amount, total, terms;
}

String _n(Object? v, {int decimals = 2}) {
  final x = (v as num?) ?? 0;
  return x == x.roundToDouble() && decimals == 0 ? x.toInt().toString() : x.toStringAsFixed(decimals);
}

String _q(Object? v) {
  final x = (v as num?) ?? 0;
  return x == x.roundToDouble() ? x.toInt().toString() : x.toStringAsFixed(2);
}

/// A purchase order as an A4 PDF (M13-B3): farm name, PO number and dates, supplier (name, GSTIN), the lines
/// (item, qty + unit, rate, tax %, freight share, amount) and the total, then the quote's terms. Hindi item and
/// party names print through the bundled Noto Sans Devanagari fallback. [fonts] is for tests (no asset bundle).
Future<List<int>> purchaseOrderPdf(
  Map<String, dynamic> po, {
  required String farmName,
  required PoLabels l,
  List<pw.Font>? fonts,
}) async {
  final f =
      fonts ??
      [
        pw.Font.ttf(await rootBundle.load('assets/fonts/NotoSans-Bold.ttf')),
        pw.Font.ttf(await rootBundle.load('assets/fonts/NotoSans-Regular.ttf')),
        pw.Font.ttf(await rootBundle.load('assets/fonts/NotoSansDevanagari-Regular.ttf')),
      ];
  final bold = f.first, regular = f.length > 1 ? f[1] : f.first;
  final fallback = f.length > 2 ? [f[2]] : <pw.Font>[];
  final lines = ((po['lines'] as List?) ?? const []).cast<Map<String, dynamic>>();
  final rfq = po['rfq'] as Map<String, dynamic>?;
  num amount(Map<String, dynamic> x) {
    final q = (x['qty'] as num?) ?? 0, p = (x['price'] as num?) ?? 0, t = (x['tax_pct'] as num?) ?? 0;
    return q * p * (1 + t / 100) + ((x['freight'] as num?) ?? 0);
  }

  final total = lines.fold<num>(0, (s, x) => s + amount(x));
  final head = pw.TextStyle(font: bold, fontSize: 9, fontFallback: fallback);
  final cell = pw.TextStyle(font: regular, fontSize: 9, fontFallback: fallback);
  final no = '${po['po_no'] ?? ''}';
  final doc = pw.Document(title: '${l.title} $no');
  doc.addPage(
    pw.MultiPage(
      pageFormat: PdfPageFormat.a4,
      theme: pw.ThemeData.withFont(base: regular, bold: bold, fontFallback: fallback),
      build: (_) => [
        pw.Row(
          crossAxisAlignment: pw.CrossAxisAlignment.start,
          children: [
            pw.Expanded(
              child: pw.Column(
                crossAxisAlignment: pw.CrossAxisAlignment.start,
                children: [
                  pw.Text(
                    farmName,
                    style: pw.TextStyle(font: bold, fontSize: 16, fontFallback: fallback),
                  ),
                  pw.SizedBox(height: 4),
                  pw.Text(l.title, style: pw.TextStyle(font: regular, fontSize: 12)),
                ],
              ),
            ),
            pw.Column(
              crossAxisAlignment: pw.CrossAxisAlignment.end,
              children: [
                pw.Text('${l.poNo} $no', style: pw.TextStyle(font: bold, fontSize: 12)),
                pw.Text('${l.date}: ${po['ordered_on'] ?? po['date'] ?? ''}', style: cell),
                if (po['expected_on'] != null) pw.Text('${l.deliverBy}: ${po['expected_on']}', style: cell),
              ],
            ),
          ],
        ),
        pw.SizedBox(height: 16),
        pw.Text(l.to, style: head),
        pw.Text(
          '${po['party_name'] ?? '—'}',
          style: pw.TextStyle(font: regular, fontSize: 11, fontFallback: fallback),
        ),
        if ('${po['party_gstin'] ?? ''}'.isNotEmpty) pw.Text('GSTIN ${po['party_gstin']}', style: cell),
        pw.SizedBox(height: 16),
        pw.TableHelper.fromTextArray(
          headerStyle: head,
          cellStyle: cell,
          headerDecoration: const pw.BoxDecoration(color: PdfColors.grey200),
          cellAlignments: {
            1: pw.Alignment.centerRight,
            2: pw.Alignment.centerRight,
            3: pw.Alignment.centerRight,
            4: pw.Alignment.centerRight,
            5: pw.Alignment.centerRight,
          },
          headers: [l.item, l.qty, l.rate, l.tax, l.freight, l.amount],
          data: [
            for (final x in lines)
              [
                '${x['item_name'] ?? ''}',
                '${_q(x['qty'])} ${x['unit'] ?? ''}',
                x['price'] == null ? '—' : _n(x['price']),
                _n(x['tax_pct'], decimals: 0),
                _n(x['freight']),
                _n(amount(x)),
              ],
          ],
        ),
        pw.SizedBox(height: 8),
        pw.Align(
          alignment: pw.Alignment.centerRight,
          child: pw.Text('${l.total}: ${_n(total)}', style: pw.TextStyle(font: bold, fontSize: 12)),
        ),
        if ('${rfq?['terms'] ?? ''}'.isNotEmpty) ...[
          pw.SizedBox(height: 16),
          pw.Text(l.terms, style: head),
          pw.Text('${rfq!['terms']}', style: cell),
        ],
      ],
    ),
  );
  return doc.save();
}
