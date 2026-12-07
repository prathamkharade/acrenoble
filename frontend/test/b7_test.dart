// M10c-B7 records, assets, sensors screens: the generic record form (create/edit/clear/required/delete), rollup
// chart helpers (ranges, last-year alignment), asset valuation shown (hidden without see_money), meter chart +
// year on year, device alert bounds write, inspection findings write, plan limits form → unlimited, months parse.

import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/admin/data/admin_repository.dart';
import 'package:app/features/admin/presentation/admin_ref.dart';
import 'package:app/features/assets/presentation/asset_page.dart';
import 'package:app/features/assets/presentation/device_page.dart';
import 'package:app/features/assets/presentation/meter_page.dart';
import 'package:app/features/insights/presentation/months_view.dart';
import 'package:app/features/records/presentation/documents.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/shared/data/entity_api.dart';
import 'package:app/shared/widgets/mini_chart.dart';
import 'package:app/shared/widgets/record_form.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _Api extends EntityApi {
  _Api(this.data) : super(Dio());
  final Map<String, Map<String, dynamic>> data;
  final calls = <(String, String, Map<String, dynamic>)>[];

  @override
  Future<PageData<ApiRow>> list(String path, ListQuery q, String? cursor) async =>
      PageData.fromJson(data[path] ?? const {'items': []}, ApiRow.new);
  @override
  Future<Map<String, dynamic>> get(String path, [Map<String, dynamic>? q]) async {
    final k = q == null ? path : '$path?${q.entries.map((e) => '${e.key}=${e.value}').join('&')}';
    return data[k] ?? data[path] ?? const {'items': []};
  }

  @override
  Future<Map<String, dynamic>> post(String path, Map<String, dynamic> body) async {
    calls.add(('POST', path, body));
    return const {};
  }

  @override
  Future<Map<String, dynamic>> create(String path, Map<String, dynamic> body) async {
    calls.add(('CREATE', path, body));
    return const {};
  }

  @override
  Future<Map<String, dynamic>> patch(String path, int version, Map<String, dynamic> body) async {
    calls.add(('PATCH', path, {...body, '_version': version}));
    return const {};
  }

  @override
  Future<void> delete(String path) async => calls.add(('DELETE', path, const {}));

  // Offline-capable writes (M10c-B10) record like the online ones.
  @override
  Future<Map<String, dynamic>?> send(String method, String path, [Map<String, dynamic>? body]) async {
    if (method == 'PATCH') {
      final b = {...?body};
      final v = b.remove('version') as int? ?? 1;
      return patch(path, v, b);
    }
    if (method == 'DELETE') {
      await delete(path);
      return const {};
    }
    return post(path, body ?? const {});
  }

  @override
  Future<Map<String, dynamic>?> createOffline(String path, Map<String, dynamic> body) => create(path, body);
  @override
  Future<FieldOptions> options(String path, String Function(Map<String, dynamic>) label, {String id = 'id'}) async =>
      const [('a1', 'Activity one')];
  @override
  Future<FieldOptions> lookups(String list, String lang) async => const [('l1', 'Lookup one')];
  @override
  Future<FieldOptions> members() async => const [('u1', 'Ravi')];
}

class _Access extends OrgAccessController {
  _Access(this.money);
  final bool money;
  @override
  Future<OrgAccess> build() async => OrgAccess(isOwner: true, seeMoney: money);
}

Widget _app(_Api api, Widget home, {bool money = true}) => ProviderScope(
  overrides: [entityApiProvider.overrideWithValue(api), orgAccessProvider.overrideWith(() => _Access(money))],
  child: MaterialApp(
    localizationsDelegates: AppLocalizations.localizationsDelegates,
    supportedLocales: AppLocalizations.supportedLocales,
    home: home,
  ),
);

/// A button that opens [showRecordForm] and keeps the result.
class _Opener extends StatelessWidget {
  const _Opener(this.open, this.out);
  final Future<Map<String, dynamic>?> Function(BuildContext) open;
  final List<Map<String, dynamic>?> out;

  @override
  Widget build(BuildContext context) => Scaffold(
    body: Builder(
      builder: (c) => TextButton(key: const Key('open'), onPressed: () async => out.add(await open(c)), child: const Text('open')),
    ),
  );
}

void main() {
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('b7').path));

  const fields = [
    FieldSpec('title', 'Title', FieldKind.text, required: true),
    FieldSpec('count', 'Count', FieldKind.integer, min: 0, max: 10),
    FieldSpec('sev', 'Severity', FieldKind.choice, options: [('a', 'A'), ('b', 'B')]),
    FieldSpec('closed', 'Closed', FieldKind.toggle),
    FieldSpec('steps', 'Steps', FieldKind.lines),
    FieldSpec('kind', 'Kind', FieldKind.text, createOnly: true),
  ];

  testWidgets('record form: create sends set fields, required and range checked', (t) async {
    final out = <Map<String, dynamic>?>[];
    await t.pumpWidget(_app(_Api({}), _Opener((c) => showRecordForm(c, title: 'New', fields: fields), out)));
    await t.tap(find.byKey(const Key('open')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('form-save')));
    await t.pumpAndSettle();
    expect(find.text('Required'), findsOneWidget);
    await t.enterText(find.byKey(const Key('form-title')), ' Soil audit ');
    await t.enterText(find.byKey(const Key('form-count')), '11');
    await t.tap(find.byKey(const Key('form-save')));
    await t.pumpAndSettle();
    expect(find.text('Out of range'), findsOneWidget);
    await t.enterText(find.byKey(const Key('form-count')), '3');
    await t.enterText(find.byKey(const Key('form-steps')), 'one\n\n two ');
    await t.tap(find.byKey(const Key('form-save')));
    await t.pumpAndSettle();
    expect(out.single, {
      'title': 'Soil audit',
      'count': 3,
      'closed': false,
      'steps': ['one', 'two'],
    });
  });

  testWidgets('record form: edit sends only changes, cleared → null, delete asks first', (t) async {
    final out = <Map<String, dynamic>?>[];
    final init = {'title': 'Audit', 'count': 4, 'sev': 'a', 'closed': false, 'kind': 'x', 'version': 2};
    await t.pumpWidget(
      _app(
        _Api({}),
        _Opener((c) => showRecordForm(c, title: 'Edit', fields: fields, initial: init, canDelete: true), out),
      ),
    );
    await t.tap(find.byKey(const Key('open')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('form-kind')), findsNothing); // create-only
    await t.enterText(find.byKey(const Key('form-count')), '');
    await t.tap(find.byKey(const Key('form-closed')));
    await t.tap(find.byKey(const Key('form-save')));
    await t.pumpAndSettle();
    expect(out.last, {'count': null, 'closed': true});

    await t.tap(find.byKey(const Key('open')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('form-delete')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('form-delete-yes')));
    await t.pumpAndSettle();
    expect(out.last, {'_delete': true});
  });

  test('rollup helpers: ranges, points, last year lined up by date', () {
    final today = DateTime(2026, 12, 7);
    expect(rollupRange('day', today), ('day', '2026-11-08', '2026-12-07'));
    expect(rollupRange('month', today), ('month', '2026-01-01', '2026-12-07'));
    expect(rollupRange('day', today, yearsBack: 1).$3, '2025-12-07');
    final cur = rollupPoints({
      'cumulative': true,
      'items': [
        {'bucket': '2026-12-01', 'delta': 5, 'avg': 99},
        {'bucket': '2026-12-02', 'delta': 7},
      ],
    });
    expect([for (final p in cur) p.value], [5, 7]);
    final lvl = rollupPoints({
      'cumulative': false,
      'items': [
        {'bucket': '2026-12-01', 'avg': 3, 'min': 1, 'max': 4},
      ],
    });
    expect((lvl.single.value, lvl.single.low, lvl.single.high), (3, 1, 4));
    final prev = [const ChartPoint('2025-11-29', 2), const ChartPoint('2025-12-05', 9)];
    expect([for (final p in alignLastYear(cur, prev)) p.value], [2, 9]); // within ±3 days
  });

  testWidgets('asset page shows book value and depreciation; hidden without see_money', (t) async {
    final api = _Api({
      '/v1/assets/a1': {
        'id': 'a1',
        'name': 'Tractor',
        'status': 'active',
        'hour_meter': 120,
        'cost': 100000,
        'book_value': 80000,
        'depreciation_per_year': 10000,
        'version': 1,
        'plans': [
          {'id': 'p1', 'name': 'Oil change', 'due': true, 'hours_left': -5},
        ],
      },
    });
    await t.pumpWidget(_app(api, const AssetPage(assetId: 'a1')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('asset-book')), findsOneWidget);
    expect(find.text('80000'), findsOneWidget);
    expect(find.byKey(const Key('plan-Oil change')), findsOneWidget);
    await t.tap(find.byKey(const Key('plan-done-Oil change')));
    await t.pumpAndSettle();
    expect(api.calls.single.$2, '/v1/maintenance-plans/p1/done');
    expect(api.calls.single.$3['hours'], 120);

    await t.pumpWidget(const SizedBox()); // new ProviderScope: access is read once per container
    await t.pumpWidget(_app(api, const AssetPage(assetId: 'a1'), money: false));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('asset-book')), findsNothing);
  });

  testWidgets('meter page: chart, total and year on year', (t) async {
    final now = DateTime.now();
    final (_, f, to) = rollupRange('day', now);
    final (_, pf, pt) = rollupRange('day', now, yearsBack: 1);
    final d = ymd(now), pd = ymd(DateTime(now.year - 1, now.month, now.day));
    final api = _Api({
      '/v1/meters/m1': {'id': 'm1', 'name': 'Pump kWh', 'kind': 'electricity', 'unit': 'kWh', 'version': 1},
      '/v1/meters/m1/rollup?bucket=day&from=$f&to=$to': {
        'cumulative': true,
        'total': 30,
        'items': [
          {'bucket': d, 'delta': 30},
        ],
      },
      '/v1/meters/m1/rollup?bucket=day&from=$pf&to=$pt': {
        'cumulative': true,
        'total': 20,
        'items': [
          {'bucket': pd, 'delta': 20},
        ],
      },
    });
    await t.pumpWidget(_app(api, const MeterPage(meterId: 'm1')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('meter-chart')), findsOneWidget);
    expect(find.text('Total 30 kWh'), findsOneWidget);
    expect(find.text('+50 % vs last year'), findsOneWidget);
    expect(find.byKey(const Key('meter-edit')), findsOneWidget);
  });

  testWidgets('device page: alert bounds write the device alerts map', (t) async {
    final api = _Api({
      '/v1/devices/d1': {
        'id': 'd1',
        'name': 'Probe',
        'status': 'active',
        'version': 3,
        'model': {'vendor': 'Acme', 'model': 'S1', 'actuator': false},
        'meters': [
          {'id': 'm1', 'metric_key': 'moisture_15', 'name': 'Moisture', 'unit': '%', 'alert_min': 20, 'alert_max': null},
        ],
      },
    });
    await t.pumpWidget(_app(api, const DevicePage(deviceId: 'd1')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('device-bounds-moisture_15')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('bounds-max')), '45');
    await t.tap(find.byKey(const Key('bounds-save')));
    await t.pumpAndSettle();
    final c = api.calls.single;
    expect((c.$1, c.$2), ('PATCH', '/v1/devices/d1'));
    expect(c.$3, {
      'alerts': {
        'moisture_15': {'min': 20, 'max': 45},
      },
      '_version': 3,
    });
  });

  testWidgets('inspection page opened by id (router route) loads the inspection', (t) async {
    final api = _Api({
      '/v1/inspections/i9': {'id': 'i9', 'date': '2026-11-30', 'authority': 'FSSAI', 'version': 2},
    });
    await t.pumpWidget(_app(api, const InspectionPage(id: 'i9')));
    await t.pumpAndSettle();
    expect(find.text('2026-11-30 · FSSAI'), findsOneWidget);
  });

  testWidgets('inspection page: a finding is created under its inspection', (t) async {
    final api = _Api({});
    await t.pumpWidget(
      _app(
        api,
        InspectionPage(
          id: 'i1',
          row: ApiRow({'id': 'i1', 'date': '2026-12-01', 'authority': 'APEDA', 'version': 1}),
          onChanged: () {},
        ),
      ),
    );
    await t.pumpAndSettle();
    expect(find.text('No findings recorded'), findsOneWidget);
    await t.tap(find.byKey(const Key('finding-add')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('finding-description')), 'No spray log for plot 4');
    await t.tap(find.byKey(const Key('finding-save')));
    await t.pumpAndSettle();
    final c = api.calls.single;
    expect((c.$1, c.$2, c.$3['inspection_id'], c.$3['description']), (
      'CREATE',
      '/v1/inspection-findings',
      'i1',
      'No spray log for plot 4',
    ));
  });

  testWidgets('plan form: cleared limits become unlimited, acres → m²', (t) async {
    final out = <Map<String, dynamic>?>[];
    const plan = Plan({
      'id': 'p1',
      'code': 'farm',
      'name': 'Farm',
      'max_members': 10,
      'max_area_m2': 40468.564224,
      'active': true,
      'version': 2,
    });
    await t.pumpWidget(_app(_Api({}), _Opener((c) => planForm(c, plan), out)));
    await t.tap(find.byKey(const Key('open')));
    await t.pumpAndSettle();
    expect(find.text('10'), findsWidgets); // acres shown
    await t.enterText(find.byKey(const Key('plan-max_members')), '');
    await t.enterText(find.byKey(const Key('plan-max_area_value')), '20');
    await t.tap(find.byKey(const Key('plan-save')));
    await t.pumpAndSettle();
    expect(out.single!['unlimited'], ['max_members']);
    expect(out.single!.containsKey('max_members'), isFalse);
    expect((out.single!['max_area_m2'] as num).round(), 80937);
  });

  test('months: metric_facts by month', () {
    final m = monthMetrics({
      'items': [
        {
          'month': '2026-03',
          'metrics': {
            'kwh': {'value': 120, 'unit': 'kWh'},
          },
        },
      ],
    });
    expect(m['03']!['kwh'], (120, 'kWh'));
  });

  test('document content types', () {
    expect(contentTypeOf('PDF'), 'application/pdf');
    expect(contentTypeOf('xlsx'), contains('spreadsheetml'));
    expect(contentTypeOf(null), 'application/octet-stream');
  });
}
