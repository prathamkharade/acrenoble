// M13-B6 end-to-end: electricity bills, solar savings, market prices on the phone against the real API.
// Self-contained: its own farm (by API), the owner signs in through the UI, then only this milestone's steps.
// Run alone (~2 min after the build):
//   E2E_TEST=m13_b6 bash tool/e2e_android.sh
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';

import 'e2e_support.dart';

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  testWidgets('M13-B6: bills, solar ROI, market prices', (t) => runE2E(t, _flow));
}

Future<void> _flow(WidgetTester t) async {
  final run = DateTime.now().millisecondsSinceEpoch % 100000000;
  await startApp();

  step('setup: farm, solar plant with meters and 12 months of readings, 11 bills, a subsidy, a tomato lot (API)');
  final admin = await Api.loginAdmin();
  final (_, regions) = await admin.call('GET', '/v1/ref/regions?country=IN');
  final mh = (regions['items'] as List).cast<Map<String, dynamic>>().firstWhere((r) => r['name'] == 'Maharashtra');
  final (stO, org) = await admin.call('POST', '/v1/admin/orgs', {
    'code': 'e2esun$run',
    'name': 'E2E solar $run',
    'country_code': 'IN',
    'region_id': mh['id'],
    'owner': {'name': 'Owner', 'login': 'owner'},
    'age_confirmed': true,
  });
  expect(stO, 201, reason: '$org');
  final owner = (org['owner'] as Map).cast<String, dynamic>();
  final temp = await Api.login(owner['username'] as String, owner['temporary_password'] as String);
  final (stP, _) = await temp.call('POST', '/v1/auth/password/change', {
    'current_password': owner['temporary_password'],
    'new_password': e2eNewPassword,
  });
  expect(stP, 204);
  final a = await Api.login(owner['username'] as String, e2eNewPassword);
  String ymd(DateTime d) => '${d.year}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';
  Future<Map<String, dynamic>> post(String path, Map<String, dynamic> body) async {
    final (st, out) = await a.call('POST', path, body);
    expect(st, 201, reason: '$path $out');
    return out;
  }

  final farm = await post('/v1/farms', {'name': 'Sun'});
  final (_, types) = await a.call('GET', '/v1/ref/lookups/asset_type');
  final tractorType = (types['items'] as List).cast<Map<String, dynamic>>().firstWhere((v) => v['code'] == 'tractor');
  final plant = await post('/v1/assets', {
    'type': tractorType['id'],
    'name': 'Rooftop solar',
    'cost': 300000,
    'useful_life_y': 25,
    'farm_id': farm['id'],
  });
  Future<Map<String, dynamic>> meter(String kind, String name, {bool onPlant = true}) => post('/v1/meters', {
    'kind': kind,
    'name': name,
    'unit': 'kwh',
    'farm_id': farm['id'],
    'cumulative': true,
    if (onPlant) 'target_type': 'asset',
    if (onPlant) 'target_id': plant['id'],
  });
  final solar = await meter('solar', 'Solar gen');
  final export = await meter('grid_export', 'Export');
  final grid = await meter('electricity', 'Grid meter', onPlant: false);
  // readings at midnight India time on the 1st of each month, 12 months back to this month
  final now = DateTime.now().toUtc().add(const Duration(hours: 5, minutes: 30));
  for (var i = 12; i >= 0; i--) {
    final ts = DateTime.utc(
      now.year,
      now.month - i,
      1,
    ).subtract(const Duration(hours: 5, minutes: 30)).toIso8601String();
    final k = 12 - i;
    for (final (m, v) in [(solar, 500 * k), (export, 100 * k), (grid, 300 * k)]) {
      await post('/v1/readings', {'meter_id': m['id'], 'ts': ts, 'value': v});
    }
  }
  final board = await post('/v1/parties', {'kind': 'supplier', 'name': 'MSEDCL'});
  for (var i = 12; i >= 2; i--) {
    final from = DateTime(now.year, now.month - i, 1);
    await post('/v1/utility-bills', {
      'meter_id': grid['id'],
      'provider_id': board['id'],
      'period_from': ymd(from),
      'period_to': ymd(DateTime(from.year, from.month + 1, 0)),
      'units_billed': 300,
      'energy': 2400,
      'export_kwh': 100,
      'export_credit': 300,
      'total': 2100,
    });
  }
  final (stF, _) = await a.call('POST', '/v1/finance-records', {
    'kind': 'subsidy',
    'title': 'PM-KUSUM',
    'amount': 90000,
    'asset_id': plant['id'],
    'status': 'received',
  });
  expect(stF, 201);
  final (_, crops) = await a.call('GET', '/v1/catalog?filter[kind]=crop&q=Tomato&limit=20');
  final tomato = (crops['items'] as List).cast<Map<String, dynamic>>().firstWhere((c) => c['name'] == 'Tomato');
  final (_, seasons) = await a.call('GET', '/v1/ref/lookups/season');
  final rabi = (seasons['items'] as List).cast<Map<String, dynamic>>().firstWhere((v) => v['code'] == 'rabi');
  final (_, block) = await a.call('POST', '/v1/blocks', {'farm_id': farm['id'], 'name': 'B1'});
  final field = await post('/v1/fields', {'block_id': block['id'], 'name': 'North'});
  final cb = await post('/v1/crop-batches', {
    'farm_id': farm['id'],
    'crop_id': tomato['id'],
    'season': rabi['id'],
    'year': now.year,
    'name': 'Tomato rabi',
    'start_date': ymd(now.subtract(const Duration(days: 40))),
  });
  await post('/v1/lots', {
    'qty': 100,
    'unit': 'kg',
    'crop_batch_id': cb['id'],
    'sources': [
      {'field_id': field['id']},
    ],
  });
  await signIn(t, owner['username'] as String, e2eNewPassword);
  await pumpUntil(t, find.text('Settings'));
  await settle(t);

  Future<void> tapKey(Key k) async {
    await pumpUntil(t, find.byKey(k));
    await t.ensureVisible(find.byKey(k));
    await settle(t);
    await t.tap(find.byKey(k));
    await settle(t);
  }

  Future<void> tabNamed(String name) async {
    final f = find.descendant(of: find.byType(TabBar), matching: find.text(name));
    await pumpUntil(t, f);
    await t.ensureVisible(f);
    await settle(t);
    await t.tap(f);
    await settle(t);
  }

  Future<void> openMore(String key) async {
    await t.tap(find.text('Settings').last);
    await settle(t);
    await revealMore(t, key);
    await tapKey(Key(key));
  }

  // ===== M13-B6 bills: last month's bill typed on the phone (no provider → paid in cash); 300 metered = no mismatch.
  step('bills UI: add last month\'s bill');
  await openMore('more-assets');
  await tabNamed('Bills');
  await tapKey(const Key('bill-add'));
  await pumpUntil(t, find.byKey(const Key('bill-total')));
  for (final (k, v) in [
    ('units', '300'),
    ('energy', '2400'),
    ('export-kwh', '100'),
    ('export-credit', '300'),
    ('total', '2100'),
  ]) {
    await t.ensureVisible(find.byKey(Key('bill-$k')));
    await t.enterText(find.byKey(Key('bill-$k')), v);
  }
  await settle(t);
  await tapKey(const Key('bill-save'));
  final last = DateTime(now.year, now.month - 1, 1);
  await pumpUntil(t, find.byKey(Key('bill-${ymd(last)}')));
  final (_, bills) = await a.call(
    'GET',
    '/v1/utility-bills?filter[period_to]=${ymd(DateTime(last.year, last.month + 1, 0))}',
  );
  final typed = (bills['items'] as List).cast<Map<String, dynamic>>().single;
  expect(typed['units_metered'], 300);
  expect(typed['mismatch'], false);
  expect(typed['status'], 'paid');

  // ===== solar: 12 months × (400 self-used × ₹8 + 100 exported × ₹3) = ₹3,500 a month; ₹2,10,000 net → 60 months
  step('solar UI: the plant page shows the payback');
  await tabNamed('Machines');
  await tapKey(const Key('asset-Rooftop solar'));
  await tapKey(const Key('asset-open'));
  await pumpUntil(t, find.byKey(const Key('solar-title')));
  await t.ensureVisible(find.byKey(const Key('solar-title')));
  await settle(t);
  expect(find.text('Pays for itself in 5 years (60 months)'), findsOneWidget);
  expect(find.text('Return over its life: 400%'), findsOneWidget);
  await t.pageBack();
  await settle(t);

  // ===== market prices: pasted CSV → the sale form hints ₹25 a kg for the tomato lot and the gap to the typed price
  step('market prices UI: import a CSV; the sale form shows the hint');
  await openMore('more-stock');
  await tabNamed('Market prices');
  await tapKey(const Key('price-import'));
  await pumpUntil(t, find.byKey(const Key('price-csv')));
  await t.enterText(
    find.byKey(const Key('price-csv')),
    'crop,market,date,modal,unit\nTomato,Pune,${ymd(now)},2500,quintal\n',
  );
  await tapKey(const Key('price-import-go'));
  await pumpUntil(t, find.text('1 added, 0 updated, 0 rows skipped'));
  await t.tap(find.text('Close').last);
  await settle(t);
  await pumpUntil(t, find.byKey(const Key('price-Tomato-Pune')));

  await openMore('more-harvest');
  await tabNamed('Sales');
  await tapKey(const Key('harvest-new-sale'));
  await pumpUntil(t, find.byKey(const Key('sale-price')));
  await t.enterText(find.byKey(const Key('sale-price')), '23');
  await settle(t);
  await pumpUntil(t, find.byKey(const Key('sale-market-hint')));
  final hint = t.widget<Text>(find.byKey(const Key('sale-market-hint'))).data!;
  expect(hint, contains('Market: 25 per kg at Pune'));
  expect(hint, contains('8% below market'));
  step('done');
}
