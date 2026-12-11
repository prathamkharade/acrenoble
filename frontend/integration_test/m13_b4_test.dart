// M13-B4 end-to-end: trips & cold chain on the phone against the real API. Self-contained: its own farm (by API),
// the owner signs in through the UI, then only this milestone's steps. Run alone (~2 min after the build):
//   E2E_TEST=m13_b4 bash tool/e2e_android.sh
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';

import 'e2e_support.dart';

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  testWidgets('M13-B4: trips & cold chain', (t) => runE2E(t, _flow));
}

Future<void> _flow(WidgetTester t) async {
  final run = DateTime.now().millisecondsSinceEpoch % 100000000;
  await startApp();

  step('setup: a farm with a plot (API), owner signs in (UI)');
  final admin = await Api.loginAdmin();
  final (_, regions) = await admin.call('GET', '/v1/ref/regions?country=IN');
  final mh = (regions['items'] as List).cast<Map<String, dynamic>>().firstWhere((r) => r['name'] == 'Maharashtra');
  final (stO, org) = await admin.call('POST', '/v1/admin/orgs', {
    'code': 'e2etrip$run',
    'name': 'E2E trips $run',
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
  final (_, field) = await a.call('POST', '/v1/fields', {'block_id': block['id'], 'name': 'East'});
  final (_, p2) = await a.call('POST', '/v1/plots', {'field_id': field['id'], 'name': 'P2'});
  await signIn(t, owner['username'] as String, e2eNewPassword);
  await pumpUntil(t, find.text('Settings'));
  await settle(t);

  Future<void> openMore(String key, Object ready) async {
    await t.tap(find.text('Settings').last);
    await settle(t);
    await pumpUntil(t, find.byType(ListView));
    for (var i = 0; i < 20 && find.byKey(Key(key)).evaluate().isEmpty; i++) {
      await t.drag(find.byType(ListView).first, const Offset(0, -200));
      await settle(t);
    }
    await t.ensureVisible(find.byKey(Key(key)));
    await settle(t);
    await t.tap(find.byKey(Key(key)));
    await pumpUntil(t, ready is Finder ? ready : find.byKey(ready as Key));
    await settle(t);
  }

  Future<void> stockTab(String name) async {
    final f = find.descendant(of: find.byType(TabBar), matching: find.text(name));
    await pumpUntil(t, f);
    await t.ensureVisible(f);
    await settle(t);
    await t.tap(f);
    await settle(t);
  }

  Future<void> tapKey(Key k) async {
    await pumpUntil(t, find.byKey(k));
    await t.ensureVisible(find.byKey(k));
    await settle(t);
    await t.tap(find.byKey(k));
    await settle(t);
  }

  Future<Map<String, dynamic>> pollApi(String path, bool Function(Map<String, dynamic>) ok, String what) async {
    for (var i = 0; i < 50; i++) {
      await t.pump(const Duration(milliseconds: 200));
      final (_, out) = await a.call('GET', path);
      if (ok(out)) return out;
    }
    throw TestFailure('$what never reached the API ($path)');
  }

  // ===== M13-B4: trips & cold chain — a trip planned in the UI (hired truck, 2–8 °C), a lot loaded and the trip
  // started on the phone; the cargo is out of range for 40 min (an earlier reading by API, the latest typed in the
  // UI) → excursion on the trip page, lot flagged; delivered in the UI with freight → freight in the books.
  step('trips UI: plan a hired 2–8 °C trip, load a lot; it leaves');
  final (stTl, tripLot) = await a.call('POST', '/v1/lots', {
    'qty': 40,
    'unit': 'kg',
    'sources': [
      {'plot_id': p2['id']},
    ],
  });
  expect(stTl, 201, reason: '$tripLot');
  await openMore('more-stock', const Key('stock-add-item'));
  await stockTab('Trips');
  await tapKey(const Key('stock-new-trip'));
  await pumpUntil(t, find.byKey(const Key('trip-vehicle-no')));
  await t.enterText(find.byKey(const Key('trip-vehicle-no')), 'MH12AB1234');
  // the form is a lazy list: scroll each field into view (top to bottom) before typing
  Future<void> typeIn(String key, String text) async {
    await t.scrollUntilVisible(
      find.byKey(Key(key)),
      200,
      scrollable: find.descendant(of: find.byKey(const Key('trip-form')), matching: find.byType(Scrollable)).first,
    );
    await settle(t);
    await t.enterText(find.byKey(Key(key)), text);
  }

  await typeIn('trip-freight', '500');
  await typeIn('trip-tmin', '2');
  await typeIn('trip-tmax', '8');
  await tapKey(const Key('trip-save'));
  await pumpUntil(t, find.byKey(const Key('trip-detail')));
  final (_, tripList) = await a.call('GET', '/v1/trips?sort=-updated_at&limit=1');
  final trip = (tripList['items'] as List).first as Map<String, dynamic>;
  expect(trip['temp_max'], 8);
  expect(trip['freight'], 500);
  // the trip page is a lazy list too: scroll to a control before tapping it
  Future<void> onTrip(Key k, {bool tap = true}) async {
    await pumpUntil(t, find.byKey(const Key('trip-detail')));
    final list = find.descendant(of: find.byKey(const Key('trip-detail')), matching: find.byType(Scrollable)).first;
    await t.drag(list, const Offset(0, 3000)); // back to the top: the search below only scrolls down
    await settle(t);
    await t.scrollUntilVisible(find.byKey(k), 200, scrollable: list);
    await settle(t);
    if (tap) {
      await t.tap(find.byKey(k));
      await settle(t);
    }
  }

  await onTrip(const Key('trip-add-load'));
  await tapKey(Key('trip-lot-${tripLot['id']}'));
  await pollApi('/v1/trips/${trip['id']}', (o) => (o['loads'] as List).length == 1, 'lot loaded');
  // left an hour ago (by API: the cold-chain window starts at departure, and the earliest reading is 40 min back)
  final (stDep, dep) = await a.call('POST', '/v1/trips/${trip['id']}/depart', {
    'at': DateTime.now().toUtc().subtract(const Duration(hours: 1)).toIso8601String(),
  });
  expect(stDep, 200, reason: '$dep');
  await t.pageBack(); // reopen the trip page so it shows the departure
  await settle(t);
  await stockTab('Trips');
  await tapKey(Key('trip-${trip['id']}'));

  step('trips UI: 9 °C for 40 min → excursion shown, lot flagged');
  final (stR, r0) = await a.call('POST', '/v1/trips/${trip['id']}/readings', {
    'value': 9,
    'ts': DateTime.now().toUtc().subtract(const Duration(minutes: 40)).toIso8601String(),
  });
  expect(stR, 201, reason: '$r0');
  await onTrip(const Key('trip-add-reading'));
  await pumpUntil(t, find.byKey(const Key('trip-ask-v')));
  await t.enterText(find.byKey(const Key('trip-ask-v')), '9');
  await tapKey(const Key('trip-ask-ok'));
  final withEx = await pollApi('/v1/trips/${trip['id']}', (o) => (o['excursions'] as List).isNotEmpty, 'excursion');
  await onTrip(Key('trip-excursion-${((withEx['excursions'] as List).first as Map)['id']}'), tap: false);
  final (_, flagged) = await a.call('GET', '/v1/lots/${tripLot['id']}');
  expect(flagged['cold_excursion'], true);
  final (_, coldAlerts) = await a.call('GET', '/v1/alerts?rule=cold_excursion');
  expect((coldAlerts['items'] as List), isNotEmpty);

  step('trips UI: delivered with proof → freight in the books');
  final freightBefore = await () async {
    final (_, accs) = await a.call('GET', '/v1/ledger/accounts');
    return ((accs['items'] as List).cast<Map<String, dynamic>>().firstWhere(
              (x) => x['system_key'] == 'freight',
            )['balance']
            as num?) ??
        0;
  }();
  await onTrip(const Key('trip-deliver'));
  await pumpUntil(t, find.byKey(const Key('trip-ask-by')));
  await t.enterText(find.byKey(const Key('trip-ask-by')), 'Store manager');
  await tapKey(const Key('trip-ask-ok'));
  await pollApi('/v1/trips/${trip['id']}', (o) => o['status'] == 'delivered', 'trip delivered');
  final (_, accs) = await a.call('GET', '/v1/ledger/accounts');
  final freightAfter =
      (accs['items'] as List).cast<Map<String, dynamic>>().firstWhere((x) => x['system_key'] == 'freight')['balance']
          as num;
  expect(freightAfter - freightBefore, 500);
  expect((await a.call('GET', '/v1/ledger/reports/trial-balance')).$2['difference'], 0);
  await t.pageBack(); // trip page → Stock
  await settle(t);
}
