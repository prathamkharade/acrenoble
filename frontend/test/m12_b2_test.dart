import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/network/api_exception.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/livestock/presentation/animal_page.dart';
import 'package:app/features/livestock/presentation/group_page.dart';
import 'package:app/features/livestock/presentation/livestock_page.dart';
import 'package:app/features/livestock/presentation/livestock_specs.dart';
import 'package:app/features/work/data/work_repository.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/shared/data/entity_api.dart';
import 'package:app/shared/widgets/record_form.dart' show FieldOptions;
import 'package:cupertino_ui/cupertino_ui.dart' show GlobalCupertinoLocalizations;
import 'package:dio/dio.dart';
import 'package:flutter_localizations/flutter_localizations.dart' show GlobalWidgetsLocalizations;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

final _today = DateTime.now();
String _d(int n) {
  final d = _today.add(Duration(days: n));
  return '${d.year}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';
}

final _cow = {
  'milk_withheld': _d(3),
  'meat_withheld': _d(21),
  'expected_birth_on': _d(150),
  'id': 'c1',
  'tag': 'IN-1001',
  'name': 'Gauri',
  'sex': 'f',
  'status': 'active',
  'version': 2,
  'farm_id': 'f1',
  'group_id': 'g1',
  'species_id': 's1',
  'born_on': '2021-03-01',
  'last_weight_kg': 412.5,
};
final _herd = {
  'id': 'g1',
  'name': 'Milking',
  'kind': 'herd',
  'farm_id': 'f1',
  'species_id': 's1',
  'version': 1,
  'animal_count': 1,
};

class _FakeRepo extends WorkRepository {
  // M12-B5: no numbers in these tests (the card hides itself)
  @override
  Future<Map<String, dynamic>> animalNumbers(String animalId) async => {'metrics': <Object>[]};

  _FakeRepo() : super(Dio(), Outbox(Dio()));
  final lists = <(String, ListQuery)>[];
  final recorded = <(String, Map<String, dynamic>)>[];
  final bulk = <Map<String, dynamic>>[];
  final patches = <(String, String, Map<String, dynamic>)>[];
  int withdrawalRefusals = 0; // patch / bulk status answer meat_withdrawal this many times

  @override
  Future<Map<String, dynamic>?> animalBulk(String groupId, Map<String, dynamic> body) async {
    if (body['action'] == 'status' && body['withdrawal_override'] == null && withdrawalRefusals-- > 0) {
      throw ApiException('meat_withdrawal', 'In meat withdrawal until ${_d(21)}', status: 422);
    }
    bulk.add({...body, '_group': groupId});
    return {'changed': body['count'] ?? 1};
  }

  @override
  Future<WorkRow> patch(String table, WorkRow row, Map<String, dynamic> changes) async {
    if (table == 'animals' && changes['withdrawal_override'] == null && withdrawalRefusals-- > 0) {
      throw ApiException('meat_withdrawal', 'In meat withdrawal until ${_d(21)}', status: 422);
    }
    patches.add((table, row.id, changes));
    return WorkRow({...row.json, ...changes});
  }

  @override
  Future<PageData<WorkRow>> list(
    String table,
    ListQuery q,
    String? cursor, {
    Map<String, String> extra = const {},
  }) async {
    lists.add((table, q));
    if (q.filters['due'] == 'true') {
      return PageData([
        WorkRow({
          'id': 'd1',
          'kind': 'vaccination',
          'animal_id': 'c1',
          'animal_tag': 'IN-1001',
          'item_name': 'FMD vaccine',
          'next_due_on': _d(-2),
          'date': _d(-182),
          'version': 1,
        }),
      ]);
    }
    if (q.filters.containsKey('expected_birth_on][lte')) {
      return PageData([
        WorkRow({..._cow, 'status': 'pregnant'}),
      ]);
    }
    return PageData([
      if (table == 'animals') WorkRow(_cow),
      if (table == 'animal_groups') WorkRow({..._herd, 'head_count': null}),
    ]);
  }

  @override
  Future<WorkRow> get(String table, String id) async =>
      WorkRow(table == 'animals' ? (id == 'b1' ? {..._cow, 'id': 'b1', 'sex': 'm', 'tag': 'B-1'} : _cow) : _herd);

  @override
  Future<List<WorkRow>> children(String table, Map<String, String> filter, {String sort = '-date'}) async => [
    if (table == 'animal_events')
      WorkRow({
        'id': 'e1',
        'kind': 'treatment',
        'date': _d(0),
        'item_id': 'i1',
        'item_name': 'Oxytetracycline',
        'qty': 20,
        'withdrawal_milk_until': _d(3),
        'measures': {'milk_withdrawal_days': 3, '_issued_qty': 20},
        'version': 1,
      }),
    if (table == 'animals') WorkRow(_cow),
  ];

  @override
  Future<WorkRow> record(String table, Map<String, dynamic> body) async {
    recorded.add((table, body));
    return WorkRow({'id': 'x${recorded.length}', 'version': 1, ...body});
  }
}

class _FakeApi extends EntityApi {
  _FakeApi() : super(Dio());
  @override
  Future<FieldOptions> options(String path, String Function(Map<String, dynamic>) label, {String id = 'id'}) async =>
      path.startsWith('/v1/items') ? [('i1', 'Oxytetracycline (ml)')] : [('b1', 'B-1')];
  @override
  Future<FieldOptions> lookups(String list, String lang) async => [('r1', 'Sold')];
}

class _Access extends OrgAccessController {
  _Access(this.a);
  final OrgAccess a;
  @override
  Future<OrgAccess> build() async => a;
}

Future<_FakeRepo> _pump(WidgetTester t, Widget page, {Locale locale = const Locale('en'), _FakeRepo? fake}) async {
  final repo = fake ?? _FakeRepo();
  await t.pumpWidget(
    ProviderScope(
      overrides: [
        workRepositoryProvider.overrideWithValue(repo),
        entityApiProvider.overrideWithValue(_FakeApi()),
        orgAccessProvider.overrideWith(() => _Access(const OrgAccess(isOwner: true))),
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
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('m12b2').path));

  Future<void> pick(WidgetTester t, String key, String option) async {
    await t.ensureVisible(find.byKey(Key(key)));
    await t.tap(find.byKey(Key(key)));
    await t.pumpAndSettle();
    await t.tap(find.text(option).last);
    await t.pumpAndSettle();
  }

  Future<void> save(WidgetTester t, String prefix) async {
    await t.ensureVisible(find.byKey(Key('$prefix-save')));
    await t.tap(find.byKey(Key('$prefix-save')));
    await t.pumpAndSettle();
  }

  testWidgets('animal page: withheld milk and meat, expected birth, health and breeding actions', (t) async {
    await _pump(t, const AnimalPage(animalId: 'c1'));
    expect(find.text('Milk / eggs not for sale until ${_d(3)}'), findsWidgets);
    expect(find.text('Not for meat until ${_d(21)}'), findsOneWidget);
    expect(find.text('Expected birth: ${_d(150)}'), findsOneWidget);
    expect(find.byKey(const Key('animal-health')), findsOneWidget);
    expect(find.byKey(const Key('animal-breeding')), findsOneWidget);
    await t.scrollUntilVisible(find.textContaining('Oxytetracycline × 20'), 150, scrollable: find.byType(Scrollable).first);
    expect(find.textContaining('Oxytetracycline × 20'), findsOneWidget, reason: 'timeline names the medicine');
  });

  testWidgets('a bull has no breeding button', (t) async {
    await _pump(t, const AnimalPage(animalId: 'b1'));
    expect(find.byKey(const Key('animal-health')), findsOneWidget);
    expect(find.byKey(const Key('animal-breeding')), findsNothing);
  });

  testWidgets('health: medicine, dose and a withdrawal override go in one event', (t) async {
    final repo = await _pump(t, const AnimalPage(animalId: 'c1'));
    await t.tap(find.byKey(const Key('animal-health')));
    await t.pumpAndSettle();
    await pick(t, 'health-form-item_id', 'Oxytetracycline (ml)');
    await t.enterText(find.byKey(const Key('health-form-qty')), '20');
    await t.enterText(find.byKey(const Key('health-form-milk_withdrawal_days')), '5');
    await save(t, 'health-form');
    final (table, body) = repo.recorded.single;
    expect(table, 'animal_events');
    expect(body['kind'], 'treatment');
    expect(body['animal_id'], 'c1');
    expect(body['item_id'], 'i1');
    expect(body['qty'], 20);
    expect(body['measures'], {'milk_withdrawal_days': 5});
  });

  testWidgets('breeding: service with a bull, then a birth with two young', (t) async {
    final repo = await _pump(t, const AnimalPage(animalId: 'c1'));
    await t.tap(find.byKey(const Key('animal-breeding')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('breed-service')));
    await t.pumpAndSettle();
    await pick(t, 'service-form-method', 'Bull');
    await pick(t, 'service-form-sire_id', 'B-1');
    await save(t, 'service-form');
    expect(repo.recorded.last.$2['kind'], 'service');
    expect(repo.recorded.last.$2['measures'], {'method': 'bull', 'sire_id': 'b1'});

    await t.tap(find.byKey(const Key('animal-breeding')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('breed-birth')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('birth-form-tag1')), 'C-1-25');
    await t.enterText(find.byKey(const Key('birth-form-name1')), 'Kamdhenu');
    await t.ensureVisible(find.byKey(const Key('birth-form-tag2')));
    await t.enterText(find.byKey(const Key('birth-form-tag2')), 'C-1-26');
    await save(t, 'birth-form');
    final b = repo.recorded.last.$2;
    expect(b['kind'], 'birth');
    expect(b.keys.where((k) => k.startsWith('tag') || k.startsWith('sex')), isEmpty);
    expect(b['measures'], {
      'offspring': [
        {'tag': 'C-1-25', 'sex': 'f', 'name': 'Kamdhenu'},
        {'tag': 'C-1-26', 'sex': 'f'},
      ],
    });
  });

  testWidgets('pregnancy check sends pregnant / open as the result', (t) async {
    final repo = await _pump(t, const AnimalPage(animalId: 'c1'));
    await t.tap(find.byKey(const Key('animal-breeding')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('breed-pregnancy_check')));
    await t.pumpAndSettle();
    await pick(t, 'pc-form-result', 'Not pregnant');
    await save(t, 'pc-form');
    expect(repo.recorded.last.$2['kind'], 'pregnancy_check');
    expect(repo.recorded.last.$2['result'], 'open');
  });

  testWidgets('selling inside the meat withdrawal asks for the reason and sends it', (t) async {
    final fake = _FakeRepo()..withdrawalRefusals = 1;
    await _pump(t, const AnimalPage(animalId: 'c1'), fake: fake);
    await t.ensureVisible(find.byKey(const Key('animal-exit')));
    await t.tap(find.byKey(const Key('animal-exit')));
    await t.pumpAndSettle();
    await save(t, 'exit-form');
    expect(find.text('Still in meat withdrawal'), findsOneWidget);
    await t.enterText(find.byKey(const Key('withdrawal-reason')), 'Vet advised, not for food');
    await t.tap(find.byKey(const Key('withdrawal-reason-save')));
    await t.pumpAndSettle();
    expect(fake.patches.single.$3['status'], 'sold');
    expect(fake.patches.single.$3['withdrawal_override'], 'Vet advised, not for food');
  });

  testWidgets('bulk sale inside the withdrawal: reason asked once, sent with the selection', (t) async {
    final fake = _FakeRepo()..withdrawalRefusals = 1;
    await _pump(t, const GroupPage(groupId: 'g1'), fake: fake);
    await t.longPress(find.text('IN-1001 · Gauri'));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('bulk-exit')));
    await t.pumpAndSettle();
    await save(t, 'exit-form');
    await t.enterText(find.byKey(const Key('withdrawal-reason')), 'Outbreak');
    await t.tap(find.byKey(const Key('withdrawal-reason-save')));
    await t.pumpAndSettle();
    expect(fake.bulk.single['withdrawal_override'], 'Outbreak');
    expect(fake.bulk.single['animal_ids'], ['c1']);
  });

  testWidgets('bulk record carries the medicine and withdrawal override', (t) async {
    final repo = await _pump(t, const GroupPage(groupId: 'g1'));
    await t.tap(find.byKey(const Key('group-select')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('bulk-record')));
    await t.pumpAndSettle();
    await pick(t, 'bulk-event-form-kind', 'Deworming');
    await pick(t, 'bulk-event-form-item_id', 'Oxytetracycline (ml)');
    await t.ensureVisible(find.byKey(const Key('bulk-event-form-meat_withdrawal_days')));
    await t.enterText(find.byKey(const Key('bulk-event-form-meat_withdrawal_days')), '10');
    await save(t, 'bulk-event-form');
    final b = repo.bulk.single;
    expect(b['kind'], 'deworming');
    expect(b['item_id'], 'i1');
    expect(b['measures'], {'meat_withdrawal_days': 10});
    expect(b.containsKey('animal_ids'), isFalse, reason: 'whole group');
  });

  testWidgets('Due tab: overdue dose and expected birth, each opens the animal', (t) async {
    final repo = await _pump(t, const LivestockPage());
    await t.ensureVisible(find.byKey(const Key('tab-due')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('tab-due')));
    await t.pumpAndSettle();
    expect(find.text('IN-1001 · Vaccination · FMD vaccine'), findsOneWidget);
    expect(find.textContaining('Overdue'), findsOneWidget);
    expect(find.text('Expected birth: ${_d(150)}'), findsOneWidget);
    expect(find.byKey(const Key('livestock-add-animal')), findsNothing, reason: 'no add button on Due');
    final due = repo.lists.firstWhere((x) => x.$2.filters['due'] == 'true').$2;
    expect(due.sort, 'next_due_on');
    expect(due.filters['next_due_on][lte'], _d(14));
  });

  test('withDose moves withdrawal overrides into measures and keeps other measures', () {
    expect(LivestockForms.withDose({'kind': 'treatment', 'milk_withdrawal_days': 3, 'qty': 2}), {
      'kind': 'treatment',
      'qty': 2,
      'measures': {'milk_withdrawal_days': 3},
    });
    expect(LivestockForms.withDose({'kind': 'note'}), {'kind': 'note'});
    expect(LivestockForms.withDose({'kind': 'weight'}, {'weight_kg': 4}), {
      'kind': 'weight',
      'measures': {'weight_kg': 4},
    });
  });

  testWidgets('Hindi: animal page with withdrawal and breeding renders without overflow', (t) async {
    await _pump(t, const AnimalPage(animalId: 'c1'), locale: const Locale('hi'));
    expect(find.textContaining('मांस के लिए नहीं'), findsOneWidget);
    expect(t.takeException(), isNull);
  });
}
