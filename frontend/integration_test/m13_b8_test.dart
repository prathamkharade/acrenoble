// M13-B8 end-to-end: the M13 screens no other device step opens — profit and loss, balance sheet, cash book, an
// account's ledger, reversing a journal, and a market price typed by hand.
// Self-contained: its own farm (by API), the owner signs in through the UI, then only these steps.
// Run alone (~2 min after the build):
//   E2E_TEST=m13_b8 bash tool/e2e_android.sh
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:material_ui/material_ui.dart';

import 'e2e_support.dart';

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  testWidgets('M13-B8: books reports, account ledger, journal reversal, manual market price', (t) => runE2E(t, _flow));
}

Future<void> _flow(WidgetTester t) async {
  final run = DateTime.now().millisecondsSinceEpoch % 100000000;
  final today = DateTime.now().toIso8601String().substring(0, 10);
  await startApp();

  step('setup: farm, a cash fuel expense and an owner-capital journal (API); sign in (UI)');
  final admin = await Api.loginAdmin();
  final (_, regions) = await admin.call('GET', '/v1/ref/regions?country=IN');
  final mh = (regions['items'] as List).cast<Map<String, dynamic>>().firstWhere((r) => r['name'] == 'Maharashtra');
  final (stO, org) = await admin.call('POST', '/v1/admin/orgs', {
    'code': 'e2ebooks$run',
    'name': 'E2E books $run',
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
  final (stF, _) = await a.call('POST', '/v1/farms', {'name': 'Books farm'});
  expect(stF, 201);
  final (_, cats) = await a.call('GET', '/v1/ref/lookups/expense_category');
  final fuel = ((cats['items'] as List).cast<Map<String, dynamic>>().firstWhere((x) => x['code'] == 'fuel'))['id'];
  final (stE, exp) = await a.call('POST', '/v1/expenses', {
    'date': today,
    'category': fuel,
    'amount': 1500,
    'method': 'cash',
  });
  expect(stE, 201, reason: '$exp');
  final (_, accts) = await a.call('GET', '/v1/ledger/accounts?limit=200');
  String acct(String code) =>
      (accts['items'] as List).cast<Map<String, dynamic>>().firstWhere((x) => x['code'] == code)['id'] as String;
  final narration = 'Capital $run';
  final (stJ, j) = await a.call('POST', '/v1/ledger/journals', {
    'date': today,
    'narration': narration,
    'lines': [
      {'account_id': acct('1100'), 'debit': 10000, 'credit': 0},
      {'account_id': acct('3100'), 'debit': 0, 'credit': 10000},
    ],
  });
  expect(stJ, 201, reason: '$j');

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

  Future<void> report(String key) async {
    await tapKey(const Key('books-report'));
    await t.tap(find.byKey(Key(key)).last);
    await settle(t);
  }

  // ===== reports: the fuel expense is the year's loss; cash in hand = 10,000 − 1,500
  step('books UI: profit and loss, balance sheet and cash book');
  await t.tap(find.text('Money').last);
  await settle(t);
  await tapKey(const Key('money-books'));
  await pumpUntil(t, find.byKey(const Key('books-difference')));
  expect(
    find.descendant(of: find.byKey(const Key('books-difference')), matching: find.text('Balanced')),
    findsOneWidget,
  );
  await report('report-pl');
  await pumpUntil(t, find.byKey(const Key('books-net')));
  expect(
    find.descendant(of: find.byKey(const Key('books-net')), matching: find.textContaining('1,500')),
    findsOneWidget,
  );
  await report('report-bs');
  await pumpUntil(t, find.textContaining('Cash in hand'));
  expect(find.textContaining('8,500'), findsWidgets);
  await report('report-cash');
  await pumpUntil(t, find.textContaining(narration));
  final (_, pl) = await a.call('GET', '/v1/ledger/reports/profit-loss');
  expect(pl['net_profit'], -1500, reason: '$pl');

  // ===== the cash account's own ledger: opening 0, closing 8,500
  step('books UI: an account\'s ledger');
  await tapKey(const Key('books-tab-accounts'));
  await tapKey(const Key('account-1100'));
  await tapKey(const Key('account-entries'));
  await pumpUntil(t, find.byKey(const Key('ledger-closing')));
  await t.ensureVisible(find.byKey(const Key('ledger-closing')));
  await settle(t);
  expect(
    find.descendant(of: find.byKey(const Key('ledger-closing')), matching: find.textContaining('8,500')),
    findsOneWidget,
  );
  expect(find.textContaining(narration), findsOneWidget);
  await t.pageBack();
  await settle(t);

  // ===== reverse the capital journal: a reversal entry, the original marked reversed, books still balanced
  step('books UI: reverse a journal');
  await tapKey(const Key('books-tab-journal'));
  await tapKey(Key('journal-${j['no']}'));
  await tapKey(const Key('journal-reverse'));
  await tapKey(const Key('journal-reverse-confirm'));
  for (var i = 0; ; i++) {
    final (_, o) = await a.call('GET', '/v1/ledger/journals/${j['id']}');
    if (o['reversed_by'] != null) break;
    if (i > 50) fail('journal never reversed: $o');
    await t.pump(const Duration(milliseconds: 200));
  }
  final (_, tb) = await a.call('GET', '/v1/ledger/reports/trial-balance');
  expect(tb['difference'], 0);
  await t.pageBack();
  await settle(t);

  // ===== market price typed by hand
  step('market prices UI: add a price by hand');
  await t.tap(find.text('Settings').last);
  await settle(t);
  await revealMore(t, 'more-stock');
  await tapKey(const Key('more-stock'));
  final tab = find.descendant(of: find.byType(TabBar), matching: find.text('Market prices'));
  await pumpUntil(t, tab);
  await t.ensureVisible(tab);
  await settle(t);
  await t.tap(tab);
  await settle(t);
  await tapKey(const Key('price-add'));
  await tapKey(const Key('price-crop'));
  await t.tap(find.text('Tomato').last);
  await settle(t);
  await t.enterText(find.byKey(const Key('price-market')), 'Lasalgaon $run');
  await t.enterText(find.byKey(const Key('price-modal')), '1800');
  await settle(t);
  await tapKey(const Key('price-save'));
  await pumpUntil(t, find.byKey(Key('price-Tomato-Lasalgaon $run')));
  final (_, prices) = await a.call('GET', '/v1/market-prices?filter[market]=Lasalgaon $run');
  final row = (prices['items'] as List).cast<Map<String, dynamic>>().single;
  expect(row['modal'], 1800);
  expect(row['source'], 'manual');
  step('done');
}
