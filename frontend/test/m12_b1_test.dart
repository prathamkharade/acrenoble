import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/livestock/presentation/animal_page.dart';
import 'package:app/features/livestock/presentation/group_page.dart';
import 'package:app/features/livestock/presentation/livestock_page.dart';
import 'package:app/features/work/data/work_repository.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/shared/widgets/record_form.dart' as rf;
import 'package:cupertino_ui/cupertino_ui.dart' show GlobalCupertinoLocalizations;
import 'package:dio/dio.dart';
import 'package:flutter_localizations/flutter_localizations.dart' show GlobalWidgetsLocalizations;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

final _cow = {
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

  @override
  Future<Map<String, dynamic>?> animalBulk(String groupId, Map<String, dynamic> body) async {
    bulk.add({...body, '_group': groupId});
    return {'changed': body['count'] ?? 1};
  }

  @override
  Future<WorkRow> patch(String table, WorkRow row, Map<String, dynamic> changes) async {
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
    return PageData([
      if (table == 'animals') WorkRow(_cow),
      if (table == 'animal_groups') WorkRow({..._herd, 'head_count': null}),
    ]);
  }

  @override
  Future<WorkRow> get(String table, String id) async => WorkRow(table == 'animals' ? _cow : _herd);

  @override
  Future<List<WorkRow>> children(String table, Map<String, String> filter, {String sort = '-date'}) async => [
    if (table == 'animal_events')
      WorkRow({
        'id': 'e1',
        'kind': 'weight',
        'date': '2026-12-01',
        'measures': {'weight_kg': 412.5},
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

class _Access extends OrgAccessController {
  _Access(this.a);
  final OrgAccess a;
  @override
  Future<OrgAccess> build() async => a;
}

Future<_FakeRepo> _pump(WidgetTester t, Widget page, {Locale locale = const Locale('en')}) async {
  final repo = _FakeRepo();
  await t.pumpWidget(
    ProviderScope(
      overrides: [
        workRepositoryProvider.overrideWithValue(repo),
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
  setUpAll(() async => LocalCache.initAt(Directory.systemTemp.createTempSync('m12b1').path));

  test('livestock is off until switched on — for owners too — and its tab sits before Settings', () async {
    Future<List<int>> tabs(OrgAccess a) async {
      final c = ProviderContainer(overrides: [orgAccessProvider.overrideWith(() => _Access(a))]);
      addTearDown(c.dispose);
      await c.read(orgAccessProvider.future);
      return c.read(visibleTabsProvider);
    }

    const off = OrgAccess(isOwner: true, modulesOff: {'livestock'});
    expect(off.can('livestock.view'), isFalse);
    expect(off.can('activities.view'), isTrue);
    expect(await tabs(off), [0, 1, 2, 3, 4]);
    expect(await tabs(const OrgAccess(isOwner: true, codes: {})), [0, 1, 2, 3, 5, 4]);
    expect(await tabs(const OrgAccess(codes: {'livestock.view'})), [0, 5, 4]);
    final fromJson = OrgAccess.fromJson({
      'is_owner': true,
      'permissions': <String>[],
      'modules_off': ['livestock'],
    });
    expect(fromJson.can('livestock.create'), isFalse);
  });

  test('unknown access (loading, offline with no copy) does not show an optional tab', () async {
    final c = ProviderContainer(overrides: [orgAccessProvider.overrideWith(() => _Access(const OrgAccess()))]);
    addTearDown(c.dispose);
    expect(c.read(visibleTabsProvider), [0, 1, 2, 3, 4]);
  });

  testWidgets('Animals tab lists animals on the farm and switches to those that left', (t) async {
    final repo = await _pump(t, const LivestockPage());
    expect(find.text('IN-1001 · Gauri'), findsOneWidget);
    expect(find.textContaining('Last weight 412.5 kg'), findsOneWidget);
    expect(repo.lists.last.$2.filters['status][in'], 'active,dry,pregnant,missing');
    await t.tap(find.byKey(const Key('animals-left')));
    await t.pumpAndSettle();
    expect(repo.lists.last.$2.filters['status][in'], 'sold,dead,culled');
    await t.tap(find.byKey(const Key('tab-groups')));
    await t.pumpAndSettle();
    expect(find.text('Milking'), findsOneWidget);
    expect(find.byKey(const Key('livestock-add-group')), findsOneWidget);
  });

  testWidgets('animal page shows details, actions and the history', (t) async {
    await _pump(t, const AnimalPage(animalId: 'c1'));
    expect(find.text('IN-1001'), findsOneWidget);
    expect(find.text('Gauri'), findsOneWidget);
    expect(find.byKey(const Key('animal-move')), findsOneWidget);
    expect(find.byKey(const Key('animal-exit')), findsOneWidget);
    expect(find.text('Weight'), findsOneWidget);
    expect(find.textContaining('412.5 kg'), findsWidgets);
  });

  testWidgets('add several: any number, one bulk request per 100,000, tags padded to the last number', (t) async {
    final repo = await _pump(t, const GroupPage(groupId: 'g1'));
    expect(find.text('Herd · 1 animals'), findsOneWidget);
    await t.tap(find.byKey(const Key('group-add-several')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('bulk-prefix')), 'L-');
    await t.enterText(find.byKey(const Key('bulk-first')), '1');
    await t.enterText(find.byKey(const Key('bulk-count')), '250000');
    await t.pumpAndSettle();
    expect(find.text('Tags L-000001 to L-250000'), findsOneWidget, reason: 'no cap; width of the last number');
    await t.tap(find.byKey(const Key('bulk-save')));
    await t.pumpAndSettle();
    expect(
      [for (final b in repo.bulk) (b['first'], b['count'], b['width'])],
      [(1, 100000, 6), (100001, 100000, 6), (200001, 50000, 6)],
    );
    expect(repo.bulk.every((b) => b['action'] == 'add' && b['_group'] == 'g1' && b['species_id'] == 's1'), isTrue);
    expect(repo.recorded, isEmpty, reason: 'not one write per animal');
    expect(find.text('250000 animals added'), findsOneWidget);
  });

  testWidgets('select animals: long-press one, bulk record for the selection', (t) async {
    final repo = await _pump(t, const GroupPage(groupId: 'g1'));
    await t.longPress(find.text('IN-1001 · Gauri'));
    await t.pumpAndSettle();
    expect(find.text('1 selected'), findsOneWidget);
    expect(find.byKey(const Key('bulk-move')), findsOneWidget);
    await t.tap(find.byKey(const Key('bulk-record')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('bulk-event-form-kind')));
    await t.pumpAndSettle();
    await t.tap(find.text('Vaccination').last);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('bulk-event-form-save')));
    await t.pumpAndSettle();
    expect(repo.bulk.single['action'], 'event');
    expect(repo.bulk.single['kind'], 'vaccination');
    expect(repo.bulk.single['animal_ids'], ['c1']);
    expect(find.text('1 selected'), findsNothing, reason: 'selection cleared after the action');
  });

  testWidgets('a history event can be edited: the new weight is sent as measures', (t) async {
    final repo = await _pump(t, const AnimalPage(animalId: 'c1'));
    await t.scrollUntilVisible(find.byKey(const Key('event-e1')), 150, scrollable: find.byType(Scrollable).first);
    // centred, so the Record button does not take the tap
    await Scrollable.ensureVisible(t.element(find.byKey(const Key('event-e1'))), alignment: 0.5);
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('event-e1')));
    await t.pumpAndSettle();
    await t.enterText(find.byKey(const Key('event-edit-weight_kg')), '420');
    await t.tap(find.byKey(const Key('event-edit-save')));
    await t.pumpAndSettle();
    expect(repo.patches.single.$1, 'animal_events');
    expect(repo.patches.single.$3['measures'], {'weight_kg': 420});
  });

  testWidgets('a create form prefilled with defaults sends them and shows create-only fields', (t) async {
    Map<String, dynamic>? out;
    await t.pumpWidget(
      MaterialApp(
        localizationsDelegates: AppLocalizations.localizationsDelegates,
        supportedLocales: AppLocalizations.supportedLocales,
        home: Builder(
          builder: (c) => TextButton(
            onPressed: () async => out = await rf.showRecordForm(
              c,
              title: 'Add',
              creating: true,
              initial: const {'sex': 'f'},
              fields: const [
                rf.FieldSpec('tag', 'Tag', rf.FieldKind.text, required: true),
                rf.FieldSpec('sex', 'Sex', rf.FieldKind.choice, options: [('f', 'Female'), ('m', 'Male')]),
                rf.FieldSpec('farm_id', 'Farm', rf.FieldKind.text, createOnly: true),
              ],
            ),
            child: const Text('open'),
          ),
        ),
      ),
    );
    await t.tap(find.text('open'));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('form-farm_id')), findsOneWidget, reason: 'create-only field shown');
    await t.enterText(find.byKey(const Key('form-tag')), 'A1');
    await t.tap(find.byKey(const Key('form-save')));
    await t.pumpAndSettle();
    expect(out, {'tag': 'A1', 'sex': 'f'}, reason: 'the untouched default is sent');
  });

  testWidgets('Hindi: animal page renders without overflow', (t) async {
    await _pump(t, const AnimalPage(animalId: 'c1'), locale: const Locale('hi'));
    expect(find.text('इतिहास'), findsOneWidget);
    expect(t.takeException(), isNull);
  });
}
