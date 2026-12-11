// M10c-B5: stock, money and harvest screens send what the API expects.
// Move stock (transfer, entered unit), purchase form (lines, submit), approval rule, payment form
// (purchase + sale netted, over-amount refused), sale form (two lines, discount, transport),
// sale return and complaint, lot merge.
import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/harvest/data/harvest_repository.dart';
import 'package:app/features/harvest/presentation/lot_actions.dart';
import 'package:app/features/harvest/presentation/sale_form_page.dart';
import 'package:app/features/harvest/presentation/sale_page.dart';
import 'package:app/features/money/data/money_repository.dart';
import 'package:app/features/money/presentation/payment_form_page.dart';
import 'package:app/features/stock/data/stock_repository.dart';
import 'package:app/features/stock/presentation/approval_rules_page.dart';
import 'package:app/features/stock/presentation/item_page.dart';
import 'package:app/features/stock/presentation/purchase_form_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/shared/widgets/qr_view.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';
import 'package:qr/qr.dart';

class _Stock extends StockRepository {
  _Stock() : super(Dio());
  final moves = <Map<String, dynamic>>[];
  final purchases = <Map<String, dynamic>>[];
  final rules = <Map<String, dynamic>>[];

  @override
  Future<PageData<StockRow>> list(
    String path,
    ListQuery q,
    String? cursor, {
    Map<String, String> extra = const {},
  }) async => PageData(switch (path) {
    '/v1/items' => [
      StockRow({'id': 'i1', 'name': 'Urea', 'unit': 'kg', 'balance': 500}),
      StockRow({'id': 'i2', 'name': 'Neem oil', 'unit': 'l', 'balance': 20}),
    ],
    '/v1/features' => [
      StockRow({'id': 'st1', 'name': 'Main store'}),
      StockRow({'id': 'st2', 'name': 'Field shed'}),
    ],
    '/v1/parties' => [
      StockRow({'id': 'pa1', 'name': 'Agro Mart'}),
    ],
    '/v1/org/roles' => [
      StockRow({'id': 'ro1', 'name': 'Manager'}),
    ],
    _ => <StockRow>[],
  });

  @override
  Future<StockRow> get(String path) async =>
      StockRow({'id': 'i1', 'name': 'Urea', 'unit': 'kg', 'balance': 500, 'store_id': 'st1', 'stores': []});

  @override
  Future<StockRow?> move(Map<String, dynamic> body) async {
    moves.add(body);
    return StockRow({'id': 'i1'});
  }

  @override
  Future<StockRow> savePurchase(String? id, Map<String, dynamic> body) async {
    purchases.add(body);
    return StockRow({'id': 'p1'});
  }

  @override
  Future<StockRow> saveRule(String? id, Map<String, dynamic> body) async {
    rules.add(body);
    return StockRow({'id': 'r1'});
  }
}

class _Money extends MoneyRepository {
  _Money() : super(Dio(), Outbox(Dio()));
  final sent = <(String, String, Map<String, dynamic>?)>[];

  @override
  Future<Map<String, dynamic>> getJson(String path, [Map<String, dynamic>? params]) async => switch (path) {
    '/v1/parties' => {
      'items': [
        {'id': 'pa1', 'name': 'Agro Mart'},
      ],
    },
    '/v1/purchases' => {
      'items': [
        {'id': 'p1', 'date': '2026-12-01', 'status': 'received', 'total': 1000, 'paid': 0},
        {'id': 'p2', 'date': '2026-12-02', 'status': 'draft', 'total': 50, 'paid': 0},
      ],
    },
    '/v1/sales' => {
      'items': [
        {'id': 's1', 'date': '2026-12-03', 'status': 'confirmed', 'total': 400, 'paid': 0},
      ],
    },
    _ => const {},
  };

  @override
  Future<Map<String, dynamic>> sendJson(String method, String path, [Map<String, dynamic>? body]) async {
    sent.add((method, path, body));
    return const {};
  }

  @override
  Future<Map<String, dynamic>?> sendOffline(String method, String path, Map<String, dynamic> body) =>
      sendJson(method, path, body);
}

class _Harvest extends HarvestRepository {
  _Harvest() : super(Dio(), Outbox(Dio()));
  final sales = <Map<String, dynamic>>[];
  final sent = <(String, String, Map<String, dynamic>?)>[];
  static final _lots = [
    HarvestRow({
      'id': 'l1',
      'farm_id': 'f1',
      'code': 'L1',
      'qty': 100,
      'qty_left': 80,
      'unit': 'kg',
      'status': 'in_store',
    }),
    HarvestRow({
      'id': 'l2',
      'farm_id': 'f1',
      'code': 'L2',
      'qty': 50,
      'qty_left': 50,
      'unit': 'kg',
      'status': 'in_store',
    }),
    HarvestRow({
      'id': 'l3',
      'farm_id': 'f2',
      'code': 'L3',
      'qty': 50,
      'qty_left': 50,
      'unit': 'kg',
      'status': 'in_store',
    }),
  ];

  @override
  Future<List<HarvestRow>> sellableLots() async => _lots;
  @override
  Future<List<HarvestOption>> buyers() async => const [HarvestOption('b1', 'Mandi Traders')];
  @override
  Future<List<HarvestOption>> parties(String kind) async => const [HarvestOption('t1', 'Speed Roadways')];
  @override
  Future<HarvestRow?> createSale(Map<String, dynamic> body) async {
    sales.add(body);
    return null; // queued offline
  }

  @override
  Future<Map<String, dynamic>> getJson(String path, [Map<String, dynamic>? params]) async =>
      path == '/v1/sale-complaints'
      ? {'items': <Map<String, dynamic>>[]}
      : {
          'id': 's1',
          'party_name': 'Mandi Traders',
          'date': '2026-12-06',
          'status': 'confirmed',
          'total': 2000,
          'paid': 0,
          'lines': [
            {'id': 'sl1', 'lot_id': 'l1', 'lot_code': 'L1', 'qty': 40, 'unit': 'kg', 'price': 50, 'amount': 2000},
          ],
          'returns': [],
        };

  @override
  Future<Map<String, dynamic>> sendJson(String method, String path, [Map<String, dynamic>? body]) async {
    sent.add((method, path, body));
    return {'code': 'L261207-001'};
  }
}

class _Owner extends OrgAccessController {
  @override
  Future<OrgAccess> build() async => const OrgAccess(isOwner: true, seeMoney: true, codes: {});
}

/// A host page with an "open" button, so a form can pop back.
class _Host extends StatelessWidget {
  const _Host(this.page);
  final Widget page;
  @override
  Widget build(BuildContext context) => Scaffold(
    body: Center(
      child: TextButton(
        onPressed: () => Navigator.of(context).push(MaterialPageRoute<void>(builder: (_) => page)),
        child: const Text('open'),
      ),
    ),
  );
}

Future<void> _pump(WidgetTester t, Widget page, {_Stock? stock, _Money? money, _Harvest? harvest}) async {
  t.view.physicalSize = const Size(800, 1400);
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.reset);
  await t.pumpWidget(
    ProviderScope(
      overrides: [
        stockRepositoryProvider.overrideWithValue(stock ?? _Stock()),
        moneyRepositoryProvider.overrideWithValue(money ?? _Money()),
        harvestRepositoryProvider.overrideWithValue(harvest ?? _Harvest()),
        orgAccessProvider.overrideWith(_Owner.new),
      ],
      child: MaterialApp(
        localizationsDelegates: AppLocalizations.localizationsDelegates,
        supportedLocales: AppLocalizations.supportedLocales,
        home: _Host(page),
      ),
    ),
  );
  await t.pumpAndSettle();
  await t.tap(find.text('open'));
  await t.pumpAndSettle();
}

Future<void> _pick(WidgetTester t, String key, String text) async {
  await t.ensureVisible(find.byKey(Key(key)));
  await t.tap(find.byKey(Key(key)));
  await t.pumpAndSettle();
  await t.tap(find.text(text).last);
  await t.pumpAndSettle();
}

void main() {
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('b5').path));

  testWidgets('move stock: a transfer in grams sends from/to stores and the unit', (t) async {
    final stock = _Stock();
    await _pump(t, const ItemPage(itemId: 'i1'), stock: stock);
    await t.tap(find.byKey(const Key('item-move')));
    await t.pumpAndSettle();
    await _pick(t, 'move-kind', 'Move to another store');
    await t.enterText(find.byKey(const Key('move-qty')), '2500');
    await _pick(t, 'move-unit', 'g');
    await t.tap(find.byKey(const Key('move-save')));
    await t.pumpAndSettle();
    expect(stock.moves, isEmpty, reason: 'no target store yet');
    expect(find.text('Choose a different store to move to'), findsOneWidget);
    await _pick(t, 'move-to', 'Field shed');
    await t.tap(find.byKey(const Key('move-save')));
    await t.pumpAndSettle();
    expect(stock.moves.single, {
      'item_id': 'i1',
      'kind': 'transfer',
      'qty': 2500,
      'unit': 'g',
      'store_id': 'st1',
      'to_store_id': 'st2',
    });
  });

  testWidgets('purchase form: two lines, one in quintal, saved and submitted', (t) async {
    final stock = _Stock();
    await _pump(t, const PurchaseFormPage(), stock: stock);
    await _pick(t, 'purchase-supplier', 'Agro Mart');
    await _pick(t, 'purchase-line-item-0', 'Urea');
    await t.enterText(find.byKey(const Key('purchase-line-qty-0')), '5');
    await t.enterText(find.byKey(const Key('purchase-line-price-0')), '600');
    await t.tap(find.text('kg').last);
    await t.pumpAndSettle();
    await t.tap(find.text('quintal').last);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('purchase-add-line')));
    await t.pumpAndSettle();
    await _pick(t, 'purchase-line-item-1', 'Neem oil');
    await t.enterText(find.byKey(const Key('purchase-line-qty-1')), '2');
    await t.pumpAndSettle();
    expect(find.text('3000.00'), findsOneWidget, reason: 'total = 5 × 600');
    await t.tap(find.byKey(const Key('purchase-submit')));
    await t.pumpAndSettle();
    final p = stock.purchases.single;
    expect(p['party_id'], 'pa1');
    expect(p['submit'], true);
    expect(p['is_asset'], false);
    expect(p['lines'], [
      {'item_id': 'i1', 'qty': 5, 'unit': 'quintal', 'price': 600, 'tax_pct': 0},
      {'item_id': 'i2', 'qty': 2, 'tax_pct': 0},
    ]);
    expect(find.byKey(const Key('purchase-form')), findsNothing, reason: 'form closed');
  });

  testWidgets('approval rule: payments over 10 000 need the Manager', (t) async {
    final stock = _Stock();
    await _pump(t, const ApprovalRulesPage(), stock: stock);
    expect(find.text('No approval rules: nothing waits for approval'), findsOneWidget);
    await t.tap(find.byKey(const Key('rule-add')));
    await t.pumpAndSettle();
    await _pick(t, 'rule-kind', 'Payments out');
    await t.enterText(find.byKey(const Key('rule-min')), '10000');
    await _pick(t, 'rule-role', 'Manager');
    await t.tap(find.byKey(const Key('rule-save')));
    await t.pumpAndSettle();
    expect(stock.rules.single, {'kind': 'payment', 'min_amount': 10000, 'approver_role_id': 'ro1', 'enabled': true});
  });

  testWidgets('payment out nets a purchase against a sale; more than the amount is refused', (t) async {
    final money = _Money();
    await _pump(t, const PaymentFormPage(), money: money);
    await _pick(t, 'payment-party', 'Agro Mart');
    expect(find.byKey(const Key('alloc-p2')), findsNothing, reason: 'a draft purchase cannot be paid');
    await t.enterText(find.byKey(const Key('payment-amount')), '500');
    await t.tap(find.byKey(const Key('alloc-p1')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('alloc-s1')));
    await t.pumpAndSettle();
    expect(find.text('600.00'), findsOneWidget, reason: 'net = 1000 − 400');
    await t.ensureVisible(find.byKey(const Key('payment-save')));
    await t.tap(find.byKey(const Key('payment-save')));
    await t.pumpAndSettle();
    expect(money.sent, isEmpty);
    expect(find.text('What you settle (net) must be between 0 and the amount'), findsOneWidget);
    await t.enterText(find.byKey(const Key('payment-amount')), '600');
    await t.ensureVisible(find.byKey(const Key('payment-save')));
    await t.tap(find.byKey(const Key('payment-save')));
    await t.pumpAndSettle();
    final (method, path, body) = money.sent.single;
    expect((method, path), ('POST', '/v1/payments'));
    expect(body!['direction'], 'out');
    expect(body['amount'], 600);
    expect(body['allocations'], [
      {'purchase_id': 'p1', 'amount': 1000},
      {'sale_id': 's1', 'amount': 400},
    ]);
  });

  testWidgets('sale form: two lots, discount and transport; queued offline', (t) async {
    final harvest = _Harvest();
    await _pump(t, const SaleFormPage(), harvest: harvest);
    await _pick(t, 'sale-buyer', 'Mandi Traders');
    await t.enterText(find.byKey(const Key('sale-qty')), '40');
    await t.enterText(find.byKey(const Key('sale-price')), '50');
    await t.tap(find.byKey(const Key('sale-add-line')));
    await t.pumpAndSettle();
    await _pick(t, 'sale-lot-1', 'L2 · 50 of 50 kg left');
    await t.enterText(find.byKey(const Key('sale-qty-1')), '10');
    await t.enterText(find.byKey(const Key('sale-price-1')), '40');
    await t.enterText(find.byKey(const Key('sale-discount')), '100');
    await t.ensureVisible(find.byKey(const Key('sale-transport')));
    await t.tap(find.byKey(const Key('sale-transport')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('sale-vehicle')), findsNothing, reason: 'the vehicle is on a trip since M13-B4');
    await t.enterText(find.byKey(const Key('sale-freight')), '250');
    await t.pumpAndSettle();
    expect(find.text('2300.00'), findsOneWidget, reason: '2000 + 400 − 100');
    await t.tap(find.byKey(const Key('sale-save')));
    await t.pumpAndSettle();
    expect(harvest.sales.single, {
      'party_id': 'b1',
      'lines': [
        {'lot_id': 'l1', 'qty': 40, 'price': 50},
        {'lot_id': 'l2', 'qty': 10, 'price': 40},
      ],
      'discount': 100,
      'freight': 250,
      'freight_by': 'buyer',
    });
    expect(find.text('Saved on this phone; it will sync when online'), findsOneWidget);
  });

  testWidgets('sale form: more than is left on a lot is refused before sending', (t) async {
    final harvest = _Harvest();
    await _pump(t, const SaleFormPage(), harvest: harvest);
    await t.enterText(find.byKey(const Key('sale-qty')), '81');
    await t.enterText(find.byKey(const Key('sale-price')), '50');
    await t.tap(find.byKey(const Key('sale-save')));
    await t.pumpAndSettle();
    expect(harvest.sales, isEmpty);
    expect(find.text('More than is left on lot L1'), findsOneWidget);
  });

  testWidgets('sale: a return with a refund sends refund {ref} (M10c-B11)', (t) async {
    final harvest = _Harvest();
    await _pump(t, const SalePage(saleId: 's1'), harvest: harvest);
    await t.tap(find.byKey(const Key('sale-return-sl1')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('return-qty')), '2');
    await t.enterText(find.byKey(const Key('return-credit')), '100');
    expect(find.byKey(const Key('return-refund-ref')), findsNothing);
    await t.tap(find.byKey(const Key('return-refund')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('return-refund-ref')), 'UPI-77');
    await t.tap(find.byKey(const Key('return-save')));
    await t.pumpAndSettle();
    expect(harvest.sent.last.$3, {
      'sale_line_id': 'sl1',
      'qty': 2,
      'credit': 100,
      'restock': true,
      'refund': {'ref': 'UPI-77'},
    });
  });

  testWidgets('sale: return written off with a credit; complaint added', (t) async {
    final harvest = _Harvest();
    await _pump(t, const SalePage(saleId: 's1'), harvest: harvest);
    await t.tap(find.byKey(const Key('sale-return-sl1')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('return-qty')), '5');
    await t.enterText(find.byKey(const Key('return-credit')), '250');
    await t.tap(find.text('Back into store').last);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('return-save')));
    await t.pumpAndSettle();
    expect(harvest.sent.last.$2, '/v1/sales/s1/returns');
    expect(harvest.sent.last.$3, {'sale_line_id': 'sl1', 'qty': 5, 'credit': 250, 'restock': false});

    await t.tap(find.byKey(const Key('sale-add-complaint')));
    await t.pumpAndSettle();
    await _pick(t, 'complaint-kind', 'Residue / chemical');
    await t.enterText(find.byKey(const Key('complaint-details')), 'Buyer lab found residue');
    await t.tap(find.byKey(const Key('complaint-save')));
    await t.pumpAndSettle();
    expect(harvest.sent.last.$2, '/v1/sale-complaints');
    expect(harvest.sent.last.$3, {
      'sale_id': 's1',
      'kind': 'residue',
      'lot_id': 'l1',
      'details': 'Buyer lab found residue',
    });
  });

  testWidgets('lot merge offers only lots of the same farm and unit', (t) async {
    final harvest = _Harvest();
    var reloaded = 0;
    await _pump(
      t,
      Scaffold(
        appBar: AppBar(
          actions: [
            LotActionsButton(
              lot: const {
                'id': 'l1',
                'farm_id': 'f1',
                'code': 'L1',
                'qty': 100,
                'qty_left': 80,
                'unit': 'kg',
                'status': 'in_store',
              },
              onDone: () => reloaded++,
            ),
          ],
        ),
      ),
      harvest: harvest,
    );
    await t.tap(find.byKey(const Key('lot-actions')));
    await t.pumpAndSettle();
    await t.tap(find.text('Merge lots').last);
    await t.pumpAndSettle();
    expect(find.byKey(const Key('merge-L2')), findsOneWidget);
    expect(find.byKey(const Key('merge-L3')), findsNothing, reason: 'another farm');
    await t.tap(find.byKey(const Key('merge-L2')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('merge-save')));
    await t.pumpAndSettle();
    expect(harvest.sent.single.$2, '/v1/lots/merge');
    expect(harvest.sent.single.$3, {
      'lot_ids': ['l1', 'l2'],
    });

    expect(reloaded, 1);
    expect(find.text('Merged into L261207-001'), findsOneWidget);
  });

  testWidgets('lot label carries a QR code of the lot code', (t) async {
    await _pump(
      t,
      Scaffold(
        appBar: AppBar(
          actions: [
            LotActionsButton(
              lot: const {'id': 'l9', 'code': 'L261207-004', 'qty': 0, 'qty_left': 0, 'unit': 'kg', 'status': 'sold'},
              onDone: () {},
            ),
          ],
        ),
      ),
    );
    await t.tap(find.byKey(const Key('lot-actions')));
    await t.pumpAndSettle();
    expect(find.text('Merge lots'), findsNothing, reason: 'nothing left: only the label');
    await t.tap(find.text('Label').last);
    await t.pumpAndSettle();
    final qr = t.widget<QrView>(find.byKey(const Key('lot-qr')));
    expect(qr.data, 'L261207-004');
    expect(find.bySemanticsLabel('L261207-004'), findsNWidgets(2), reason: 'the QR and the printed code');
    expect(t.takeException(), isNull);
  });

  test('QR matrix: version 1–2 symbol with the three finder patterns', () {
    final img = QrImage(
      QrCode.fromData(data: 'L261207-004', errorCorrectLevel: QrErrorCorrectLevel.M),
    );
    final n = img.moduleCount;
    expect(n, anyOf(21, 25));
    for (final (y, x) in [(0, 0), (0, n - 7), (n - 7, 0)]) {
      // a finder pattern: dark 7×7 ring around a light ring around a dark 3×3 core
      expect(img.isDark(y, x), isTrue);
      expect(img.isDark(y + 1, x + 1), isFalse);
      expect(img.isDark(y + 3, x + 3), isTrue);
    }
  });
}
