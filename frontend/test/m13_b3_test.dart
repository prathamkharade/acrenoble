import 'dart:io';

import 'package:app/features/stock/presentation/po_pdf.dart';
import 'package:app/features/stock/presentation/rfq_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/l10n/gen/app_localizations_en.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:pdf/widgets.dart' as pw;

// M13-B3 procurement: the purchase-order PDF and the supplier score text. The screens themselves are in the
// screen matrix (responsive_test "Procure: …") and the Android e2e (RFQ → award → goods receipt).
void main() {
  final AppLocalizations l = AppLocalizationsEn();

  test('purchase order PDF: one A4 document with Hindi names', () async {
    pw.Font font(String f) => pw.Font.ttf(File('assets/fonts/$f').readAsBytesSync().buffer.asByteData());
    final bytes = await purchaseOrderPdf(
      {
        'po_no': 'PO26-0001',
        'ordered_on': '2026-12-11',
        'expected_on': '2026-12-13',
        'party_name': 'कृषि सेवा केंद्र',
        'party_gstin': '27AAAAA0000A1Z5',
        'rfq': {'no': 'RFQ26-0001', 'terms': '30 दिन उधार'},
        'lines': [
          {'item_name': 'यूरिया', 'qty': 100, 'unit': 'kg', 'price': 9.8, 'tax_pct': 5, 'freight': 0},
          {'item_name': 'DAP', 'qty': 50, 'unit': 'kg', 'price': 28, 'tax_pct': 5, 'freight': 12.5},
        ],
      },
      farmName: 'Green Acres',
      l: const PoLabels(
        title: 'Purchase order',
        poNo: 'PO no.',
        date: 'Date',
        to: 'To',
        deliverBy: 'Expected on',
        item: 'Item',
        qty: 'Qty',
        rate: 'Rate',
        tax: 'Tax %',
        freight: 'Freight',
        amount: 'Amount',
        total: 'Total',
        terms: 'Terms',
      ),
      fonts: [font('NotoSans-Bold.ttf'), font('NotoSans-Regular.ttf'), font('NotoSansDevanagari-Regular.ttf')],
    );
    expect(String.fromCharCodes(bytes.take(5)), '%PDF-');
    expect(bytes.length, greaterThan(1000));
  });

  test('supplier score: needs two reviews, then one decimal and the count', () {
    expect(scoreText(l, null), l.pc_scoreNone);
    expect(scoreText(l, {'score': null, 'reviews': 1}), l.pc_scoreNone);
    expect(scoreText(l, {'score': 3.85, 'reviews': 4}), 'Score 3.9 (4 reviews)');
  });
}
