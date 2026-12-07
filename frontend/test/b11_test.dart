// M10c-B11: web push gate, plan area labels, lot label PDF, lot scan → lot page.
import 'dart:io';

import 'package:app/core/offline/outbox.dart';
import 'package:app/core/push/push.dart';
import 'package:app/features/admin/presentation/admin_ref.dart';
import 'package:app/features/harvest/data/harvest_repository.dart';
import 'package:app/features/harvest/presentation/lot_label_pdf.dart';
import 'package:app/features/harvest/presentation/lot_scan_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';
import 'package:pdf/widgets.dart' as pw;

class _Harvest extends HarvestRepository {
  _Harvest() : super(Dio(), Outbox(Dio()));
  final asked = <Map<String, dynamic>?>[];
  @override
  Future<Map<String, dynamic>> getJson(String path, [Map<String, dynamic>? params]) async {
    asked.add(params);
    return {
      'items': [
        {'id': 'x1', 'code': 'L261207-0041'},
        {'id': 'x2', 'code': 'L261207-004'},
      ],
    };
  }
}

void main() {
  test('push registers on phones, on the web only with a VAPID key, never on desktop', () {
    expect(webPushReady(isWeb: false, platform: TargetPlatform.android, vapidKey: ''), isTrue);
    expect(webPushReady(isWeb: false, platform: TargetPlatform.iOS, vapidKey: ''), isTrue);
    expect(webPushReady(isWeb: false, platform: TargetPlatform.windows, vapidKey: 'k'), isFalse);
    expect(webPushReady(isWeb: true, platform: TargetPlatform.android, vapidKey: ''), isFalse);
    expect(webPushReady(isWeb: true, platform: TargetPlatform.windows, vapidKey: 'BP-public'), isTrue);
  });

  test('plan area limit reads in acres, or hectares for whole hectares', () {
    expect(planAreaLabel(null), 'unlimited');
    expect(planAreaLabel(40 * 4046.8564224), '40 acres (16 ha)');
    expect(planAreaLabel(500000), '50 ha (124 acres)');
    expect(planAreaLabel(2 * 4046.8564224), '2 acres (0.8 ha)');
  });

  test('lot label: a one-page 100 × 70 mm PDF with a Hindi crop name', () async {
    pw.Font font(String f) => pw.Font.ttf(File('assets/fonts/$f').readAsBytesSync().buffer.asByteData());
    final bytes = await lotLabelPdf(
      {'code': 'L261207-004', 'crop_name': 'प्याज़', 'date': '2026-12-07', 'grade_code': 'a'},
      qtyText: '40 kg',
      fonts: [font('NotoSans-Bold.ttf'), font('NotoSans-Regular.ttf'), font('NotoSansDevanagari-Regular.ttf')],
    );
    final pdf = String.fromCharCodes(bytes.take(8));
    expect(pdf, startsWith('%PDF-'));
    expect(String.fromCharCodes(bytes).contains('/Count 1'), isTrue, reason: 'one page');
    expect(lotLabelFormat.width, closeTo(283.46, 0.01)); // 100 mm in points
    expect(lotLabelFormat.height, closeTo(198.43, 0.01));
  });

  test('scanned code → the lot with exactly that code (not a longer one)', () async {
    final h = _Harvest();
    expect((await findLotByCode(h, ' l261207-004 '))!['id'], 'x2');
    expect(h.asked.single, {'q': 'l261207-004', 'limit': 20});
    expect(await findLotByCode(h, 'L999'), isNull);
    expect(await findLotByCode(h, ''), isNull);
  });

  testWidgets('scan page: a typed code opens the lot; an unknown one says so', (t) async {
    final router = GoRouter(
      routes: [
        GoRoute(path: '/', builder: (_, _) => const LotScanPage(camera: false)),
        GoRoute(path: '/settings/harvest/lot/:id', builder: (_, s) => Text('lot ${s.pathParameters['id']}')),
      ],
    );
    await t.pumpWidget(
      ProviderScope(
        overrides: [harvestRepositoryProvider.overrideWithValue(_Harvest())],
        child: MaterialApp.router(
          routerConfig: router,
          localizationsDelegates: AppLocalizations.localizationsDelegates,
          supportedLocales: AppLocalizations.supportedLocales,
        ),
      ),
    );
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('lot-scan-code')), 'L404');
    await t.tap(find.byKey(const Key('lot-scan-go')));
    await t.pumpAndSettle();
    expect(find.text('No lot with code L404'), findsOneWidget);
    await t.enterText(find.byKey(const Key('lot-scan-code')), 'L261207-004');
    await t.tap(find.byKey(const Key('lot-scan-go')));
    await t.pumpAndSettle();
    expect(find.text('lot x2'), findsOneWidget);
  });
}
