import 'package:app/core/access/org_access.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/features/stock/data/stock_repository.dart';
import 'package:app/features/stock/presentation/approvals_page.dart';
import 'package:app/features/stock/presentation/stock_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _FakeRepo extends StockRepository {
  _FakeRepo() : super(Dio());
  final calls = <String>[];
  var purchaseStatus = 'approved';
  var approvals = [
    {
      'id': 'ap1',
      'kind': 'purchase',
      'summary': 'Purchase of 1 line(s)',
      'requester_name': 'Sanjay',
      'amount': 15000,
      'can_decide': true,
    },
  ];

  @override
  Future<PageData<StockRow>> list(
    String path,
    ListQuery q,
    String? cursor, {
    Map<String, String> extra = const {},
  }) async {
    final rows = switch (path) {
      '/v1/items' => [
        {'id': 'i1', 'name': 'Testacloprid', 'unit': 'l', 'balance': 3, 'low': true},
        {'id': 'i2', 'name': 'Urea', 'unit': 'kg', 'balance': 250.5, 'low': false},
      ],
      '/v1/purchases' => [
        {
          'id': 'p1',
          'party_name': 'Agro Kendra',
          'date': '2026-12-06',
          'status': purchaseStatus,
          'lines': [{}],
        },
      ],
      _ => approvals,
    };
    return PageData([for (final r in rows) StockRow(r)]);
  }

  @override
  Future<StockRow> receive(String purchaseId) async {
    calls.add('receive $purchaseId');
    purchaseStatus = 'received';
    return StockRow({'id': purchaseId});
  }

  @override
  Future<StockRow> decide(String approvalId, {required bool approve, String comment = ''}) async {
    calls.add('${approve ? 'approve' : 'reject'} $approvalId');
    approvals = [];
    return StockRow({'id': approvalId});
  }
}

class _Access extends OrgAccessController {
  _Access(this.codes);
  final Set<String> codes;
  @override
  Future<OrgAccess> build() async => OrgAccess(codes: codes);
}

Widget _app(_FakeRepo repo, Set<String> codes, Widget home) => ProviderScope(
  overrides: [stockRepositoryProvider.overrideWithValue(repo), orgAccessProvider.overrideWith(() => _Access(codes))],
  child: MaterialApp(
    localizationsDelegates: AppLocalizations.localizationsDelegates,
    supportedLocales: AppLocalizations.supportedLocales,
    home: home,
  ),
);

void main() {
  testWidgets('Stock lists items with balance and a low-stock badge; receives an approved purchase', (t) async {
    final repo = _FakeRepo();
    await t.pumpWidget(
      _app(repo, {'stock.view', 'stock.create', 'purchases.view', 'purchases.edit'}, const StockPage()),
    );
    await t.pumpAndSettle();
    expect(find.text('Testacloprid'), findsOneWidget);
    expect(find.text('3 l in stock'), findsOneWidget);
    expect(find.text('250.50 kg in stock'), findsOneWidget);
    expect(find.text('Low stock'), findsOneWidget, reason: 'one badge, text not colour only');
    expect(find.byKey(const Key('stock-add-item')), findsOneWidget);

    await t.tap(find.text('Purchases'));
    await t.pumpAndSettle();
    expect(find.textContaining('Agro Kendra'), findsOneWidget);
    await t.tap(find.byKey(const Key('receive-p1')));
    await t.pumpAndSettle();
    expect(repo.calls, ['receive p1']);
    expect(find.byKey(const Key('receive-p1')), findsNothing);
  });

  testWidgets('a role with stock.view only: no purchases tab, no add button', (t) async {
    await t.pumpWidget(_app(_FakeRepo(), {'stock.view'}, const StockPage()));
    await t.pumpAndSettle();
    expect(find.text('Purchases'), findsNothing);
    expect(find.byKey(const Key('stock-add-item')), findsNothing);
  });

  testWidgets('Approvals inbox approves a request', (t) async {
    final repo = _FakeRepo();
    await t.pumpWidget(_app(repo, {'approvals.view', 'approvals.approve'}, const ApprovalsPage()));
    await t.pumpAndSettle();
    expect(find.text('Requested by Sanjay · 15000.00'), findsOneWidget);
    await t.tap(find.byKey(const Key('approve-ap1')));
    await t.pumpAndSettle();
    expect(repo.calls, ['approve ap1']);
    expect(find.text('Nothing waiting for you'), findsOneWidget);
  });
}
