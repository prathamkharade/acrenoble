import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/network/api_exception.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/livestock/presentation/animal_page.dart';
import 'package:app/features/livestock/presentation/group_page.dart';
import 'package:app/features/livestock/presentation/production.dart';
import 'package:app/features/work/data/work_repository.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/shared/data/entity_api.dart';
import 'package:app/shared/widgets/record_form.dart' show FieldOptions, ymd;
import 'package:cupertino_ui/cupertino_ui.dart' show GlobalCupertinoLocalizations;
import 'package:dio/dio.dart';
import 'package:flutter_localizations/flutter_localizations.dart' show GlobalWidgetsLocalizations;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

// M12-B3: production session (one bulk request through the Outbox, prefilled, withheld cows marked), production
// lists on the animal and group pages, record / edit forms, selling animals (selection, whole group, count flock).

final _today = ymd(DateTime.now());
String _d(int n) => ymd(DateTime.now().add(Duration(days: n)));

final _herd = {
  'id': 'g1',
  'name': 'Milking',
  'kind': 'herd',
  'farm_id': 'f1',
  'species_id': 's1',
  'version': 1,
  'animal_count': 3,
};
final _flock = {..._herd, 'id': 'g2', 'name': 'Layers', 'kind': 'flock', 'animal_count': 0, 'head_count': 500};
Map<String, dynamic> _cow(String id, String tag, {String sex = 'f', String? withheld}) => {
  'id': id,
  'tag': tag,
  'sex': sex,
  'status': 'active',
  'version': 1,
  'farm_id': 'f1',
  'group_id': 'g1',
  'species_id': 's1',
  'milk_withheld': ?withheld,
};

class _FakeRepo extends WorkRepository {
  // M12-B5: no numbers in these tests (the card hides itself)
  @override
  Future<Map<String, dynamic>> animalNumbers(String animalId) async => {'metrics': <Object>[]};

  _FakeRepo() : super(Dio(), Outbox(Dio()));
  final sessions = <Map<String, dynamic>>[];
  final sales = <(String, Map<String, dynamic>)>[];
  final recorded = <(String, Map<String, dynamic>)>[];
  final patches = <(String, Map<String, dynamic>)>[];
  final deleted = <String>[];
  bool offline = false;
  int withdrawalRefusals = 0;

  @override
  Future<Map<String, dynamic>?> productionBulk(Map<String, dynamic> body) async {
    sessions.add(body);
    if (offline) return null;
    return {
      'created': (body['rows'] as List).length,
      'withheld': 1,
      'lots': [
        {'id': 'l1', 'code': 'L261208-001', 'qty': 15},
      ],
    };
  }

  @override
  Future<Map<String, dynamic>?> animalSale(String groupId, Map<String, dynamic> body) async {
    if (body['withdrawal_override'] == null && withdrawalRefusals-- > 0) {
      throw ApiException('meat_withdrawal', 'In meat withdrawal until ${_d(5)}', status: 422);
    }
    sales.add((groupId, body));
    return {'changed': (body['animal_ids'] as List?)?.length ?? body['count'] ?? 3, 'lot_code': 'L261208-002'};
  }

  @override
  Future<PageData<WorkRow>> list(
    String table,
    ListQuery q,
    String? cursor, {
    Map<String, String> extra = const {},
  }) async {
    if (table == 'animals' && q.filters['group_id'] == 'g1') {
      return PageData([
        WorkRow(_cow('c1', 'C-1')),
        WorkRow(_cow('c2', 'C-2')),
        WorkRow(_cow('c3', 'C-3', withheld: _d(2))),
        WorkRow(_cow('b1', 'B-1', sex: 'm')),
      ]);
    }
    if (table == 'production_records' && q.filters['session'] == 'am') {
      return PageData([
        WorkRow({'id': 'p1', 'animal_id': 'c1', 'qty': 8.5, 'version': 1}),
      ]);
    }
    return const PageData([]);
  }

  @override
  Future<WorkRow> get(String table, String id) async =>
      WorkRow(table == 'animals' ? _cow(id, 'C-1') : (id == 'g2' ? _flock : _herd));

  @override
  Future<List<WorkRow>> children(String table, Map<String, String> filter, {String sort = '-date'}) async => [
    if (table == 'production_records')
      WorkRow({
        'id': 'p1',
        'product': 'milk',
        'qty': 8.5,
        'unit': 'l',
        'date': _today,
        'session': 'am',
        'animal_tag': 'C-1',
        'lot_code': 'L261208-001',
        'quality': {'fat': 4.1},
        'version': 1,
      }),
    if (table == 'production_records')
      WorkRow({
        'id': 'p2',
        'product': 'milk',
        'qty': 6,
        'unit': 'l',
        'date': _today,
        'session': 'am',
        'animal_tag': 'C-3',
        'withheld': true,
        'version': 1,
      }),
    if (table == 'animals') WorkRow(_cow('c1', 'C-1')),
  ];

  @override
  Future<WorkRow> record(String table, Map<String, dynamic> body) async {
    recorded.add((table, body));
    return WorkRow({'id': 'x', 'version': 1, ...body});
  }

  @override
  Future<WorkRow> patch(String table, WorkRow row, Map<String, dynamic> changes) async {
    patches.add((row.id, changes));
    return WorkRow({...row.json, ...changes});
  }

  @override
  Future<bool> delete(String table, String id) async {
    deleted.add(id);
    return true;
  }
}

class _FakeApi extends EntityApi {
  _FakeApi() : super(Dio());
  @override
  Future<FieldOptions> options(String path, String Function(Map<String, dynamic>) label, {String id = 'id'}) async => [
    ('buyer1', 'Dairy co-op'),
  ];
  @override
  Future<FieldOptions> lookups(String list, String lang) async => [];
}

class _Access extends OrgAccessController {
  _Access(this.a);
  final OrgAccess a;
  @override
  Future<OrgAccess> build() async => a;
}

Future<_FakeRepo> _pump(
  WidgetTester t,
  Widget page, {
  _FakeRepo? fake,
  OrgAccess access = const OrgAccess(isOwner: true),
  Locale locale = const Locale('en'),
}) async {
  final repo = fake ?? _FakeRepo();
  await t.pumpWidget(
    ProviderScope(
      overrides: [
        workRepositoryProvider.overrideWithValue(repo),
        entityApiProvider.overrideWithValue(_FakeApi()),
        orgAccessProvider.overrideWith(() => _Access(access)),
      ],
      child: MaterialApp(
        locale: locale,
        localizationsDelegates: const [
          AppLocalizations.delegate,
          GlobalMaterialLocalizations.delegate,
          GlobalWidgetsLocalizations.delegate,
          GlobalCupertinoLocalizations.delegate,
        ],
        supportedLocales: AppLocalizations.supportedLocales,
        home: page,
      ),
    ),
  );
  await t.pumpAndSettle();
  return repo;
}

void main() {
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('m12b3').path));

  Future<void> save(WidgetTester t, String prefix) async {
    await t.ensureVisible(find.byKey(Key('$prefix-save')));
    await t.tap(find.byKey(Key('$prefix-save')));
    await t.pumpAndSettle();
  }

  testWidgets('session: cows only for milk, saved value prefilled, withheld cow marked, one request', (t) async {
    final repo = await _pump(t, const ProductionSessionPage(groupId: 'g1'));
    await t.tap(find.byKey(const Key('session-am')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('qty-b1')), findsNothing, reason: 'no milk from a bull');
    expect(t.widget<TextField>(find.byKey(const Key('qty-c1'))).controller!.text, '8.5');
    expect(find.text('Milk / eggs not for sale until ${_d(2)}'), findsOneWidget);
    await t.enterText(find.byKey(const Key('qty-c2')), '7');
    await t.enterText(find.byKey(const Key('qty-c3')), '6');
    await t.pumpAndSettle();
    expect(find.text('Total 21.5 l'), findsOneWidget);
    await t.tap(find.byKey(const Key('session-save')));
    await t.pumpAndSettle();
    final s = repo.sessions.single;
    expect(s['session'], 'am');
    expect(s['product'], 'milk');
    expect(s['unit'], 'l');
    expect(s['date'], _today);
    expect(s['rows'], [
      {'animal_id': 'c1', 'qty': 8.5},
      {'animal_id': 'c2', 'qty': 7},
      {'animal_id': 'c3', 'qty': 6},
    ]);
    expect(find.textContaining('L261208-001'), findsOneWidget);
    expect(find.textContaining('1 withheld'), findsOneWidget);
  });

  testWidgets('session offline: queued, says waiting to sync', (t) async {
    final repo = await _pump(t, const ProductionSessionPage(groupId: 'g1'), fake: _FakeRepo()..offline = true);
    await t.enterText(find.byKey(const Key('qty-c2')), '7');
    await t.tap(find.byKey(const Key('session-save')));
    await t.pumpAndSettle();
    expect(repo.sessions, hasLength(1));
    expect(find.textContaining('Waiting to sync'), findsOneWidget);
  });

  testWidgets('session of a count flock: one line for the whole group, eggs, whole numbers only', (t) async {
    final fake = _FakeRepo();
    await _pump(t, const ProductionSessionPage(groupId: 'g2'), fake: fake);
    expect(find.byKey(const Key('product-eggs')), findsOneWidget);
    expect(t.widget<ChoiceChip>(find.byKey(const Key('product-eggs'))).selected, isTrue);
    await t.enterText(find.byKey(const Key('qty-group')), '430.5');
    await t.tap(find.byKey(const Key('session-save')));
    await t.pumpAndSettle();
    expect(fake.sessions, isEmpty, reason: 'half an egg is refused before sending');
    await t.enterText(find.byKey(const Key('qty-group')), '430');
    await t.tap(find.byKey(const Key('session-save')));
    await t.pumpAndSettle();
    expect(fake.sessions.single['rows'], [
      {'group_id': 'g2', 'qty': 430},
    ]);
    expect(fake.sessions.single['unit'], 'pcs');
  });

  testWidgets('animal page lists production (withheld shown) and records with fat', (t) async {
    final repo = await _pump(t, const AnimalPage(animalId: 'c1'));
    expect(find.textContaining('Lot L261208-001'), findsOneWidget);
    expect(find.textContaining('Withheld (medicine): not sold'), findsOneWidget);
    await t.ensureVisible(find.byKey(const Key('animal-production')));
    await t.tap(find.byKey(const Key('animal-production')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('prod-form-qty')), '9');
    await t.ensureVisible(find.byKey(const Key('prod-form-fat')));
    await t.enterText(find.byKey(const Key('prod-form-fat')), '4.2');
    await save(t, 'prod-form');
    final (table, body) = repo.recorded.single;
    expect(table, 'production_records');
    expect(body['animal_id'], 'c1');
    expect(body['qty'], 9);
    expect(body['quality'], {'fat': 4.2});
    expect(body.containsKey('fat'), isFalse);
  });

  testWidgets('editing a record keeps other quality values; delete', (t) async {
    final repo = await _pump(t, const AnimalPage(animalId: 'c1'));
    await t.ensureVisible(find.byKey(const Key('prod-p1')));
    await t.tap(find.byKey(const Key('prod-p1')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('prod-edit-snf')), '8.5');
    await save(t, 'prod-edit');
    expect(repo.patches.single.$2['quality'], {'fat': 4.1, 'snf': 8.5});
    await t.ensureVisible(find.byKey(const Key('prod-p1')));
    await t.tap(find.byKey(const Key('prod-p1')));
    await t.pumpAndSettle();
    await t.ensureVisible(find.byKey(const Key('prod-edit-delete')));
    await t.tap(find.byKey(const Key('prod-edit-delete')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('prod-edit-delete-yes')));
    await t.pumpAndSettle();
    expect(repo.deleted, ['p1']);
  });

  testWidgets('group: sell the selection with buyer and price', (t) async {
    final repo = await _pump(t, const GroupPage(groupId: 'g1'));
    await t.longPress(find.text('C-1').first);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('bulk-sell')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('sell-form-price')), '45000');
    await save(t, 'sell-form');
    final (g, body) = repo.sales.single;
    expect(g, 'g1');
    expect(body['animal_ids'], ['c1']);
    expect(body['price'], 45000);
    expect(body.containsKey('all'), isFalse);
    expect(find.text('1 sold · lot L261208-002'), findsOneWidget);
  });

  testWidgets('group: select all → sell sends all; meat withdrawal asks the reason', (t) async {
    final fake = _FakeRepo()..withdrawalRefusals = 1;
    await _pump(t, const GroupPage(groupId: 'g1'), fake: fake);
    await t.tap(find.byKey(const Key('group-select')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('bulk-sell')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('sell-form-price')), '40000');
    await save(t, 'sell-form');
    await t.enterText(find.byKey(const Key('withdrawal-reason')), 'Buyer keeps them');
    await t.tap(find.byKey(const Key('withdrawal-reason-save')));
    await t.pumpAndSettle();
    final body = fake.sales.single.$2;
    expect(body['all'], isTrue);
    expect(body.containsKey('animal_ids'), isFalse);
    expect(body['withdrawal_override'], 'Buyer keeps them');
  });

  testWidgets('count flock: production tab sells a number', (t) async {
    final repo = await _pump(t, const GroupPage(groupId: 'g2'));
    await t.ensureVisible(find.byKey(const Key('group-tab-production')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('group-tab-production')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('group-session')), findsOneWidget);
    await t.tap(find.byKey(const Key('group-sell-count')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('sell-form-count')), '100');
    await t.enterText(find.byKey(const Key('sell-form-price')), '300');
    await save(t, 'sell-form');
    expect(repo.sales.single.$2['count'], 100);
  });

  testWidgets('no Sell without see-money', (t) async {
    await _pump(
      t,
      const GroupPage(groupId: 'g2'),
      access: const OrgAccess(seeMoney: false, codes: {'livestock.view', 'livestock.create', 'livestock.edit'}),
    );
    await t.ensureVisible(find.byKey(const Key('group-tab-production')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('group-tab-production')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('group-sell-count')), findsNothing);
  });

  testWidgets('Hindi session screen', (t) async {
    await _pump(t, const ProductionSessionPage(groupId: 'g1'), locale: const Locale('hi'));
    expect(find.text('दूध'), findsOneWidget);
    expect(find.text('सुबह'), findsOneWidget);
  });
}
