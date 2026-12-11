// M13-B5 end-to-end: nursery & weather damage on the phone against the real API. Self-contained: its own farm (by
// API), the owner signs in through the UI, then only this milestone's steps. Run alone (~2 min after the build):
//   E2E_TEST=m13_b5 bash tool/e2e_android.sh
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';

import 'e2e_support.dart';

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  testWidgets('M13-B5: nursery & weather damage', (t) => runE2E(t, _flow));
}

Future<void> _flow(WidgetTester t) async {
  final run = DateTime.now().millisecondsSinceEpoch % 100000000;
  await startApp();

  step('setup: farm, two fields, tomato seed in stock, a tomato crop batch, a sown nursery batch (API); sign in (UI)');
  final admin = await Api.loginAdmin();
  final (_, regions) = await admin.call('GET', '/v1/ref/regions?country=IN');
  final mh = (regions['items'] as List).cast<Map<String, dynamic>>().firstWhere((r) => r['name'] == 'Maharashtra');
  final (stO, org) = await admin.call('POST', '/v1/admin/orgs', {
    'code': 'e2enur$run',
    'name': 'E2E nursery $run',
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
  final (_, farm) = await a.call('POST', '/v1/farms', {'name': 'Home'});
  final (_, block) = await a.call('POST', '/v1/blocks', {'farm_id': farm['id'], 'name': 'B1'});
  final (_, north) = await a.call('POST', '/v1/fields', {'block_id': block['id'], 'name': 'North'});
  final (_, south) = await a.call('POST', '/v1/fields', {'block_id': block['id'], 'name': 'South'});
  final (_, store) = await a.call('GET', '/v1/ref/lookups/feature_type');
  final storeType = (store['items'] as List).cast<Map<String, dynamic>>().firstWhere((v) => v['code'] == 'store');
  final (_, shed) = await a.call('POST', '/v1/features', {
    'farm_id': farm['id'],
    'type': storeType['id'],
    'name': 'Seed store',
  });
  final (_, cats) = await a.call('GET', '/v1/ref/lookups/item_category');
  final seedCat = (cats['items'] as List).cast<Map<String, dynamic>>().firstWhere((v) => v['code'] == 'seed');
  final (stI, seed) = await a.call('POST', '/v1/items', {
    'name': 'Tomato seed',
    'category': seedCat['id'],
    'unit': 'kg',
  });
  expect(stI, 201, reason: '$seed');
  final (stM, _) = await a.call('POST', '/v1/stock-moves', {
    'item_id': seed['id'],
    'kind': 'purchase_in',
    'qty': 1,
    'unit': 'kg',
    'unit_cost': 2000,
    'store_id': shed['id'],
  });
  expect(stM, 201);
  final (_, crops) = await a.call('GET', '/v1/catalog?filter[kind]=crop&q=Tomato&limit=20');
  final tomato = (crops['items'] as List).cast<Map<String, dynamic>>().firstWhere((c) => c['name'] == 'Tomato');
  final (_, seasons) = await a.call('GET', '/v1/ref/lookups/season');
  final rabi = (seasons['items'] as List).cast<Map<String, dynamic>>().firstWhere((v) => v['code'] == 'rabi');
  final today = DateTime.now();
  String ymd(DateTime d) => '${d.year}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';
  final (stB, cb) = await a.call('POST', '/v1/crop-batches', {
    'farm_id': farm['id'],
    'crop_id': tomato['id'],
    'season': rabi['id'],
    'year': today.year,
    'name': 'Tomato rabi',
    'start_date': ymd(today.subtract(const Duration(days: 5))),
  });
  expect(stB, 201, reason: '$cb');
  for (final f in [north, south]) {
    final (st, out) = await a.call('POST', '/v1/batch-areas', {
      'batch_id': cb['id'],
      'field_id': f['id'],
      'area_m2': 2000,
    });
    expect(st, 201, reason: '$out');
  }
  final (stN, nb) = await a.call('POST', '/v1/nursery-batches', {
    'farm_id': farm['id'],
    'crop_id': tomato['id'],
    'sown_on': ymd(today.subtract(const Duration(days: 30))),
    'trays': 5,
    'cells_per_tray': 100,
    'seed_item_id': seed['id'],
    'seed_qty': 50,
    'seed_unit': 'g',
  });
  expect(stN, 201, reason: '$nb');
  expect(nb['cost'], 100);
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

  // a nursery log through the "Record" sheet: kind, then its form (qty typed; optional dropdown choice)
  Future<void> record(String kind, {int? qty, String? pick}) async {
    await tapKey(const Key('nursery-record'));
    await tapKey(Key('nursery-kind-$kind'));
    if (qty != null) {
      await pumpUntil(t, find.byKey(const Key('nlog-qty')));
      await t.enterText(find.byKey(const Key('nlog-qty')), '$qty');
    }
    if (pick != null) {
      await tapKey(const Key('nlog-crop_batch_id'));
      await pumpUntil(t, find.text(pick).last);
      await t.tap(find.text(pick).last);
      await settle(t);
    }
    await tapKey(const Key('nlog-save'));
    await pumpUntil(t, find.byKey(const Key('nursery-detail')));
    await settle(t);
  }

  // ===== M13-B5 nursery: 500 sown → 430 germinated → 30 culled → 400 transplanted into the crop batch, all typed
  // on the phone; the batch page shows 86 % germination, 93.02 % survival and the cost per seedling (₹100 / 400).
  step('nursery UI: germinated, culled, transplanted into the crop batch');
  await t.tap(find.text('Work').last);
  await settle(t);
  await tabNamed('Nursery');
  await tapKey(Key('nursery-${nb['code']}'));
  await pumpUntil(t, find.byKey(const Key('nursery-detail')));
  await record('germinated', qty: 430);
  await pumpUntil(t, find.text('Germination 86%'));
  await record('culled', qty: 30);
  await record('transplanted', qty: 400, pick: 'Tomato rabi');
  await pumpUntil(t, find.byKey(const Key('nursery-survival')));
  expect(find.text('Survival 93.02%'), findsOneWidget);
  expect(find.byKey(const Key('nursery-unit-cost')), findsOneWidget);
  final (_, nbOut) = await a.call('GET', '/v1/nursery-batches/${nb['id']}');
  expect(nbOut['transplanted'], 400);
  expect(nbOut['cost_per_seedling'], 0.25);
  final (_, cbOut) = await a.call('GET', '/v1/crop-batches/${cb['id']}');
  expect((cbOut['planting_material'] as Map)['cost'], 100);

  // ===== weather damage: a hail incident (API) is opened from Records; its damage on North is added on the phone,
  // South by API; both show on the crop batch page.
  step('weather damage UI: hail on North, shown on the crop batch');
  final (stInc, inc) = await a.call('POST', '/v1/incidents', {
    'farm_id': farm['id'],
    'date': ymd(today.subtract(const Duration(days: 2))),
    'kind': 'weather',
    'event': 'hail',
    'start_on': ymd(today.subtract(const Duration(days: 2))),
    'end_on': ymd(today.subtract(const Duration(days: 1))),
    'severity': 'high',
  });
  expect(stInc, 201, reason: '$inc');
  final (stS, _) = await a.call('POST', '/v1/incident-impacts', {
    'incident_id': inc['id'],
    'target_type': 'field',
    'target_id': south['id'],
    'area_pct': 10,
    'est_loss': 5000,
  });
  expect(stS, 201);
  await t.tap(find.text('Settings').last);
  await settle(t);
  await revealMore(t, 'more-records');
  await tapKey(const Key('more-records'));
  await tabNamed('Incidents');
  await tapKey(Key('incident-${inc['id']}'));
  await pumpUntil(t, find.byKey(const Key('incident-detail')));
  await pumpUntil(t, find.byKey(Key('damage-field-${south['id']}')));
  await tapKey(const Key('damage-add'));
  await tapKey(const Key('damage-target-field'));
  await tapKey(const Key('damage-target_id'));
  await pumpUntil(t, find.text('North').last);
  await t.tap(find.text('North').last);
  await settle(t);
  await t.enterText(find.byKey(const Key('damage-area_pct')), '30');
  await tapKey(const Key('damage-save'));
  await pumpUntil(t, find.byKey(Key('damage-field-${north['id']}')));
  final (_, dmg) = await a.call('GET', '/v1/incident-impacts?incident_id=${inc['id']}');
  expect((dmg['items'] as List).length, 2);

  await t.tap(find.text('Work').last);
  await settle(t);
  // the Work branch kept its stack: back from the nursery page to the tabs
  while (find.byKey(const Key('nursery-detail')).evaluate().isNotEmpty) {
    await t.pageBack();
    await settle(t);
  }
  await tabNamed('Crop batches');
  await tapKey(Key('batch-${cb['id']}'));
  await pumpUntil(t, find.byKey(const Key('batch-from-nursery')));
  for (var i = 0; i < 10 && find.byKey(Key('damage-field-${north['id']}')).evaluate().isEmpty; i++) {
    await t.drag(find.byKey(const Key('batch-detail')), const Offset(0, -200));
    await settle(t);
  }
  expect(find.byKey(Key('damage-field-${north['id']}')), findsOneWidget);
  expect(find.byKey(Key('damage-field-${south['id']}')), findsOneWidget);
  step('done');
}
