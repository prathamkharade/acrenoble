import 'package:app/core/access/org_access.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/features/harvest/data/harvest_repository.dart';
import 'package:app/features/harvest/presentation/harvest_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _FakeRepo extends HarvestRepository {
  _FakeRepo() : super(Dio(), Outbox(Dio()));
  final sales = <Map<String, dynamic>>[];
  final lot = {
    'id': 'l1',
    'code': 'L261206-001',
    'date': '2026-12-06',
    'qty': 100,
    'qty_left': 60,
    'unit': 'kg',
    'status': 'part_sold',
  };

  @override
  Future<PageData<HarvestRow>> list(String path, ListQuery q, String? cursor) async =>
      PageData(path == '/v1/lots' ? [HarvestRow(lot)] : [for (final s in sales) HarvestRow(s)]);

  @override
  Future<List<HarvestRow>> sellableLots() async => [HarvestRow(lot)];

  @override
  Future<List<HarvestOption>> buyers() async => const [HarvestOption('b1', 'Mandi Traders')];

  @override
  Future<HarvestRow> createSale(Map<String, dynamic> body) async {
    sales.add({'id': 's1', 'party_name': 'Mandi Traders', 'date': '2026-12-06', 'status': 'confirmed', ...body});
    return HarvestRow(sales.last);
  }
}

class _Access extends OrgAccessController {
  _Access(this.codes);
  final Set<String> codes;
  @override
  Future<OrgAccess> build() async => OrgAccess(codes: codes);
}

Widget _app(_FakeRepo repo, Set<String> codes) => ProviderScope(
  overrides: [harvestRepositoryProvider.overrideWithValue(repo), orgAccessProvider.overrideWith(() => _Access(codes))],
  child: const MaterialApp(
    localizationsDelegates: AppLocalizations.localizationsDelegates,
    supportedLocales: AppLocalizations.supportedLocales,
    home: HarvestPage(),
  ),
);

void main() {
  testWidgets('lots show what is left; a role without sales sees no Sales tab', (t) async {
    await t.pumpWidget(_app(_FakeRepo(), {'harvest.view', 'harvest.create'}));
    await t.pumpAndSettle();
    expect(find.textContaining('60 of 100 kg left'), findsOneWidget);
    expect(find.text('Sales'), findsNothing);
    expect(find.byKey(const Key('harvest-record')), findsOneWidget);
  });

  testWidgets('new sale sends the buyer and one line from a lot', (t) async {
    final repo = _FakeRepo();
    await t.pumpWidget(_app(repo, {'harvest.view', 'sales.view', 'sales.create'}));
    await t.pumpAndSettle();
    await t.tap(find.text('Sales'));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('harvest-new-sale')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('sale-buyer')));
    await t.pumpAndSettle();
    await t.tap(find.text('Mandi Traders').last);
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('sale-qty')), '40');
    await t.enterText(find.byKey(const Key('sale-price')), '50');
    await t.tap(find.byKey(const Key('sale-save')));
    await t.pumpAndSettle();
    expect(repo.sales, hasLength(1));
    expect(repo.sales.single['party_id'], 'b1');
    expect(repo.sales.single['lines'], [
      {'lot_id': 'l1', 'qty': 40, 'price': 50},
    ]);
    expect(find.textContaining('Mandi Traders'), findsOneWidget);
  });
}
