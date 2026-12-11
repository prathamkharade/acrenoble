// M13-B7 end-to-end: the visitor register on the phone against the real API.
// Self-contained: its own farm (by API), the owner signs in through the UI, then only this milestone's steps.
// Run alone (~2 min after the build):
//   E2E_TEST=m13_b7 bash tool/e2e_android.sh
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';

import 'e2e_support.dart';

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  testWidgets('M13-B7: visitor register', (t) => runE2E(t, _flow));
}

Future<void> _flow(WidgetTester t) async {
  final run = DateTime.now().millisecondsSinceEpoch % 100000000;
  await startApp();

  step('setup: farm and an overstaying visitor from two days ago (API)');
  final admin = await Api.loginAdmin();
  final (_, regions) = await admin.call('GET', '/v1/ref/regions?country=IN');
  final mh = (regions['items'] as List).cast<Map<String, dynamic>>().firstWhere((r) => r['name'] == 'Maharashtra');
  final (stO, org) = await admin.call('POST', '/v1/admin/orgs', {
    'code': 'e2egate$run',
    'name': 'E2E gate $run',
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
  final (stF, farm) = await a.call('POST', '/v1/farms', {'name': 'Gate farm'});
  expect(stF, 201);
  final (_, purposes) = await a.call('GET', '/v1/ref/lookups/visit_purpose');
  final vet = (purposes['items'] as List).cast<Map<String, dynamic>>().firstWhere((v) => v['code'] == 'vet');
  final (stV, _) = await a.call('POST', '/v1/visits', {
    'farm_id': farm['id'],
    'name': 'Dr Kale',
    'purpose': vet['id'],
    'in_at': DateTime.now().toUtc().subtract(const Duration(hours: 50)).toIso8601String(),
  });
  expect(stV, 201);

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

  Future<void> pick(String field, String option) async {
    await tapKey(Key(field));
    await pumpUntil(t, find.text(option).last);
    await t.tap(find.text(option).last);
    await settle(t);
  }

  // ===== gate: the old visit is on site and flagged; check a buyer in, then out
  step('gate UI: on site now shows the overstay');
  await t.tap(find.text('Settings').last);
  await settle(t);
  await revealMore(t, 'more-gate');
  await tapKey(const Key('more-gate'));
  await pumpUntil(t, find.byKey(const Key('visit-Dr Kale')));
  expect(find.textContaining('Still here after closing time'), findsOneWidget);

  step('gate UI: check in a buyer');
  await tapKey(const Key('gate-check-in'));
  await pumpUntil(t, find.byKey(const Key('visit-name')));
  await t.enterText(find.byKey(const Key('visit-name')), 'Ravi Traders');
  await pick('visit-purpose', 'Buyer / trader');
  await pick('visit-farm_id', 'Gate farm');
  await t.ensureVisible(find.byKey(const Key('visit-vehicle_no')));
  await t.enterText(find.byKey(const Key('visit-vehicle_no')), 'MH12AB1234');
  await tapKey(const Key('visit-chk_safety_briefing'));
  await tapKey(const Key('visit-ack'));
  await tapKey(const Key('visit-save'));
  await pumpUntil(t, find.byKey(const Key('visit-Ravi Traders')));
  final (_, onSite) = await a.call('GET', '/v1/visits?filter[on_site]=true');
  final ravi = (onSite['items'] as List)
      .cast<Map<String, dynamic>>()
      .where((v) => v['name'] == 'Ravi Traders')
      .toList();
  expect(ravi, hasLength(1), reason: 'stored once');
  expect(ravi.single['ack'], true);
  expect((ravi.single['checklist'] as Map)['safety_briefing'], true);

  step('gate UI: check both out; nobody is on site');
  await tapKey(const Key('check-out-Ravi Traders'));
  await tapKey(const Key('check-out-Dr Kale'));
  await pumpUntil(t, find.text('Nobody is on site'));
  final (_, left) = await a.call('GET', '/v1/visits?filter[on_site]=true');
  expect(left['items'], isEmpty);
  step('done');
}
