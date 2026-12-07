// M10c-B10 work & records: Outbox answers (204 = sent, offline = queued), offline task edits keep the edited
// copy, entry units (family, pack, density), catalogue attrs lines, line dialog with a unit picker (energy/fuel,
// inputs in packs), recall page.

import 'dart:io';
import 'dart:typed_data';

import 'package:app/core/offline/outbox.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/admin/presentation/admin_ref.dart' show parseAttrLines;
import 'package:app/features/farm/data/farm_repository.dart';
import 'package:app/features/harvest/data/harvest_repository.dart';
import 'package:app/features/harvest/presentation/recall_page.dart';
import 'package:app/features/stock/presentation/stock_forms.dart';
import 'package:app/features/work/data/work_repository.dart';
import 'package:app/features/work/presentation/record_lines.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_riverpod/misc.dart' show Override;
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

/// Answers every request with [status] (no body), or fails as offline.
class _Adapter implements HttpClientAdapter {
  _Adapter({this.offline = false});

  final bool offline;
  final calls = <String>[];

  @override
  Future<ResponseBody> fetch(RequestOptions o, Stream<Uint8List>? body, Future<void>? cancel) async {
    calls.add('${o.method} ${o.path} ${o.headers['Idempotency-Key'] != null}');
    if (offline) throw DioException(requestOptions: o, type: DioExceptionType.connectionError);
    return ResponseBody.fromString('', 204);
  }

  @override
  void close({bool force = false}) {}
}

Dio _dio(_Adapter a) => Dio(BaseOptions(baseUrl: 'http://x'))..httpClientAdapter = a;

class _Harvest extends HarvestRepository {
  _Harvest() : super(Dio(), Outbox(Dio()));
  final paths = <String>[];
  @override
  Future<Map<String, dynamic>> getJson(String path, [Map<String, dynamic>? params]) async {
    paths.add(path);
    return {
      'in_store': 30,
      'lots': [
        {'id': 'l1', 'code': 'L-1', 'date': '2026-11-02', 'qty': 100, 'qty_left': 0, 'unit': 'kg', 'status': 'sold'},
        {
          'id': 'l2',
          'code': 'L-1a',
          'date': '2026-11-03',
          'qty': 30,
          'qty_left': 30,
          'unit': 'kg',
          'status': 'in_store',
        },
      ],
      'buyers': [
        {
          'party_id': 'p1',
          'party_name': 'Mandi trader',
          'qty': 70,
          'sales': [
            {'sale_id': 's1', 'lot_code': 'L-1', 'date': '2026-11-05', 'qty': 70},
          ],
        },
      ],
    };
  }
}

class _Farm extends FarmRepository {
  _Farm() : super(Dio(), Outbox(Dio()));
  @override
  Future<List<Map<String, dynamic>>> chemProducts() async => [
    {'id': 'c1', 'name': 'Neem oil'},
  ];
}

Widget _app(Widget home, {List<Override> overrides = const []}) => ProviderScope(
  overrides: [...overrides],
  child: MaterialApp(
    localizationsDelegates: AppLocalizations.localizationsDelegates,
    supportedLocales: AppLocalizations.supportedLocales,
    home: home,
  ),
);

void main() {
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('b10').path));

  test('Outbox.send: a 204 counts as sent (not queued); offline is queued with its key', () async {
    final ok = Outbox(_dio(_Adapter()));
    expect(await ok.send('DELETE', '/v1/activity-lines/a/resources/r'), isNotNull);
    final a = _Adapter(offline: true);
    final off = Outbox(_dio(a));
    final before = off.pending.value;
    expect(await off.send('PATCH', '/v1/activities/a', {'status': 'done', 'version': 3}), isNull);
    expect(a.calls.single, 'PATCH /v1/activities/a true');
    expect(off.pending.value, greaterThan(before));
  });

  test('offline task edit: queued, edited copy kept (version + 1) for the next offline edit', () async {
    final out = Outbox(_dio(_Adapter(offline: true)));
    final repo = WorkRepository(_dio(_Adapter(offline: true)), out);
    final row = WorkRow({'id': 't1', 'title': 'Weed', 'status': 'todo', 'version': 4});
    final saved = await repo.patch('activities', row, {'status': 'done'});
    expect(saved.queued, isTrue);
    expect(saved.status, 'done');
    expect(saved.version, 5);
    final again = await repo.get('activities', 't1'); // offline → the kept copy
    expect(again.status, 'done');
    expect(again.version, 5);
    expect(await repo.delete('activities', 't1'), isFalse, reason: 'queued');
  });

  test('entry units: family, pack and density', () {
    final urea = {'unit': 'kg', 'pack_name': 'bag', 'pack_qty': 50};
    expect(entryUnits(urea), ['kg', 'g', 'quintal', 't', 'pack']);
    final oil = {'unit': 'l', 'density': 0.92};
    expect(entryUnits(oil), ['l', 'ml', 'kl', 'kg', 'g', 'quintal', 't']);
    expect(entryUnits({'unit': 'pcs'}), ['pcs']);
  });

  testWidgets('pack label reads "bag (50 kg)"', (t) async {
    late String label;
    await t.pumpWidget(
      _app(
        Builder(
          builder: (c) {
            label = entryUnitLabel(AppLocalizations.of(c), {'unit': 'kg', 'pack_name': 'bag', 'pack_qty': 50}, 'pack');
            return const SizedBox();
          },
        ),
      ),
    );
    expect(label, 'bag (50 kg)');
  });

  test('catalogue attrs lines are typed', () {
    expect(parseAttrLines(['n = 46', 'treated = true', 'form = granules', 'no equals sign']), {
      'n': 46,
      'treated': true,
      'form': 'granules',
    });
  });

  testWidgets('fuel line: kind, quantity, unit picker, cost with see_money', (t) async {
    Map<String, dynamic>? line;
    await t.pumpWidget(
      _app(
        Builder(
          builder: (c) => TextButton(
            onPressed: () async => line = await askLine(c, 'resources', seeMoney: true),
            child: const Text('go'),
          ),
        ),
      ),
    );
    await t.tap(find.text('go'));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('line-option')));
    await t.pumpAndSettle();
    await t.tap(find.text('Fuel used').last);
    await t.pumpAndSettle();
    expect(find.byKey(const ValueKey('line-unit-fuel')), findsOneWidget);
    await t.enterText(find.byKey(const Key('line-qty')), '12');
    await t.enterText(find.byKey(const Key('line-cost')), '1200');
    await t.tap(find.byKey(const Key('line-ok')));
    await t.pumpAndSettle();
    expect(line, containsPair('kind', 'fuel'));
    expect(line, containsPair('unit', 'l'));
    expect(line, containsPair('qty', 12));
    expect(line, containsPair('cost', 1200));
  });

  testWidgets('input line in packs: unit picker offers the bag', (t) async {
    Map<String, dynamic>? line;
    await t.pumpWidget(
      _app(
        Builder(
          builder: (c) => TextButton(
            onPressed: () async => line = await askLine(
              c,
              'inputs',
              items: [
                {'id': 'i1', 'name': 'Urea', 'unit': 'kg', 'pack_name': 'bag', 'pack_qty': 50},
              ],
            ),
            child: const Text('go'),
          ),
        ),
      ),
    );
    await t.tap(find.text('go'));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('line-option')));
    await t.pumpAndSettle();
    await t.tap(find.text('Urea').last);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const ValueKey('line-unit-i1')));
    await t.pumpAndSettle();
    await t.tap(find.text('bag (50 kg)').last);
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('line-qty')), '2');
    await t.tap(find.byKey(const Key('line-ok')));
    await t.pumpAndSettle();
    expect(line, containsPair('item_id', 'i1'));
    expect(line, containsPair('unit', 'pack'));
    expect(line, containsPair('qty', 2));
  });

  testWidgets('recall by lot: in store, lots and buyers to call', (t) async {
    final h = _Harvest();
    await t.pumpWidget(
      _app(
        const RecallPage(lotId: 'l1', code: 'L-1'),
        overrides: [harvestRepositoryProvider.overrideWithValue(h)],
      ),
    );
    await t.pumpAndSettle();
    expect(h.paths.single, '/v1/recall?lot_id=l1');
    expect(find.text('Recall L-1'), findsOneWidget);
    expect(find.text('Still in store: 30 kg'), findsOneWidget);
    expect(find.byKey(const Key('recall-lot-L-1a')), findsOneWidget);
    expect(find.text('Mandi trader'), findsOneWidget);
  });

  testWidgets('recall by product: pick product, find', (t) async {
    final h = _Harvest();
    await t.pumpWidget(
      _app(
        const RecallPage(),
        overrides: [harvestRepositoryProvider.overrideWithValue(h), farmRepositoryProvider.overrideWithValue(_Farm())],
      ),
    );
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('recall-product')));
    await t.pumpAndSettle();
    await t.tap(find.text('Neem oil').last);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('recall-find')));
    await t.pumpAndSettle();
    expect(h.paths.single, '/v1/recall?product_id=c1');
    expect(find.byKey(const Key('recall-summary')), findsOneWidget);
  });
}
