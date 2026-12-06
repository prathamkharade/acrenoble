import 'package:app/core/access/org_access.dart';
import 'package:app/core/network/api_exception.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/features/work/data/work_repository.dart';
import 'package:app/features/work/presentation/today_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

class _FakeRepo extends WorkRepository {
  _FakeRepo() : super(Dio(), Outbox(Dio()));
  final updates = <(String, Map<String, dynamic>)>[];
  bool refuse = false;

  @override
  Future<TodayData> today() async => TodayData.fromJson({
    'date': '2026-12-06',
    'overdue': [
      {
        'id': 'a1',
        'title': 'Spray F1',
        'status': 'todo',
        'priority': 'urgent',
        'version': 1,
        'due_at': '2026-12-05T12:30:00Z',
        'overdue': true,
      },
    ],
    'due_today': [
      {
        'id': 'a2',
        'title': 'Water P1',
        'status': 'todo',
        'priority': 'normal',
        'version': 3,
        // relative to now: a fixed time turns into "overdue" on the client once it has passed
        'due_at': DateTime.now().toUtc().add(const Duration(hours: 2)).toIso8601String(),
      },
    ],
    'open_observations': 2,
  });

  @override
  Future<WorkRow?> update(String table, WorkRow row, Map<String, dynamic> changes) async {
    if (refuse) throw ApiException('permission_denied', 'You do not have permission', status: 403);
    updates.add((row.id, {...changes, 'version': row.version}));
    return null;
  }
}

class _FieldViewer extends OrgAccessController {
  @override
  Future<OrgAccess> build() async => const OrgAccess(codes: {'activities.view'});
}

void main() {
  testWidgets('Today shows overdue tasks first and ticks one done', (t) async {
    final repo = _FakeRepo();
    await t.pumpWidget(
      ProviderScope(
        overrides: [workRepositoryProvider.overrideWithValue(repo)],
        child: const MaterialApp(
          localizationsDelegates: AppLocalizations.localizationsDelegates,
          supportedLocales: AppLocalizations.supportedLocales,
          home: TodayPage(),
        ),
      ),
    );
    await t.pumpAndSettle();
    expect(find.text('Overdue (1)'), findsOneWidget);
    expect(find.text('Due today (1)'), findsOneWidget);
    expect(find.text('Spray F1'), findsOneWidget);
    expect(find.text('Open observations: 2'), findsOneWidget);
    expect(
      find.byIcon(Icons.warning_amber_rounded),
      findsOneWidget,
      reason: 'overdue is shown by an icon, not colour alone',
    );

    await t.tap(find.byKey(const Key('done-a1')));
    await t.pumpAndSettle();
    expect(find.text('Spray F1'), findsNothing);
    expect(repo.updates.single.$1, 'a1');
    expect(repo.updates.single.$2, {'status': 'done', 'version': 1});
  });

  testWidgets('a refused mark-done puts the task back and says why', (t) async {
    final repo = _FakeRepo()..refuse = true;
    await t.pumpWidget(
      ProviderScope(
        overrides: [workRepositoryProvider.overrideWithValue(repo)],
        child: const MaterialApp(
          localizationsDelegates: AppLocalizations.localizationsDelegates,
          supportedLocales: AppLocalizations.supportedLocales,
          home: TodayPage(),
        ),
      ),
    );
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('done-a1')));
    await t.pumpAndSettle();
    expect(find.text('Spray F1'), findsOneWidget);
    expect(find.text('You do not have permission'), findsOneWidget);
  });

  testWidgets('a role without activities.edit/create sees no Mark done and no Record button', (t) async {
    await t.pumpWidget(
      ProviderScope(
        overrides: [workRepositoryProvider.overrideWithValue(_FakeRepo()), orgAccessProvider.overrideWith(_FieldViewer.new)],
        child: const MaterialApp(
          localizationsDelegates: AppLocalizations.localizationsDelegates,
          supportedLocales: AppLocalizations.supportedLocales,
          home: TodayPage(),
        ),
      ),
    );
    await t.pumpAndSettle();
    expect(find.text('Spray F1'), findsOneWidget, reason: 'tasks are still listed');
    expect(find.byKey(const Key('done-a1')), findsNothing);
    expect(find.byKey(const Key('record')), findsNothing);
  });

  test('WorkRow open/overdue', () {
    final r = WorkRow({'id': 'x', 'status': 'todo', 'due_at': '2020-01-01T00:00:00Z'});
    expect(r.isOpen, isTrue);
    expect(r.overdue, isTrue);
    expect(WorkRow({'id': 'y', 'status': 'done', 'due_at': '2020-01-01T00:00:00Z'}).overdue, isFalse);
  });
}
