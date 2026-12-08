import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/farm/data/farm_repository.dart';
import 'package:app/features/settings/alert_settings_page.dart';
import 'package:app/features/work/data/work_repository.dart';
import 'package:app/features/work/presentation/record_sheet.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:dio/dio.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:material_ui/material_ui.dart';

// M10c-B4: "+ Record" sends extra places and inputs/labour/machine lines with the record (one Outbox write, so a
// record made offline keeps its lines); the Alerts & costs page saves thresholds and cost rates.

class _Work extends WorkRepository {
  _Work() : super(Dio(), Outbox(Dio()));
  Map<String, dynamic>? sent;

  @override
  Future<List<Map<String, dynamic>>> pickOptions(String path) async => switch (path) {
    '/v1/items' => [
      {'id': 'i1', 'name': 'Urea', 'unit': 'kg'},
    ],
    '/v1/people' => [
      {'id': 'w1', 'name': 'Sita'},
    ],
    _ => [
      {'id': 'm1', 'name': 'Tractor'},
    ],
  };

  @override
  Future<WorkRow> record(String table, Map<String, dynamic> body) async {
    sent = body;
    return WorkRow({...body, 'id': 'new'});
  }

  @override
  Future<PageData<WorkRow>> list(
    String table,
    ListQuery q,
    String? cursor, {
    Map<String, String> extra = const {},
  }) async => const PageData([]);

  @override
  Future<TodayData> today() async => TodayData.fromJson({'date': '2026-12-07', 'overdue': [], 'due_today': []});
}

class _Farm extends FarmRepository {
  _Farm() : super(Dio(), Outbox(Dio()));
  @override
  Future<List<Map<String, dynamic>>> lookups(String key) async => [
    {
      'id': 't-weed',
      'code': 'weeding',
      'labels': {'en': 'Weeding'},
    },
  ];
  @override
  Future<List<Map<String, dynamic>>> chemProducts() async => const [];
  @override
  Future<int> sync() async => 0;
}

class _Owner extends OrgAccessController {
  @override
  Future<OrgAccess> build() async => const OrgAccess(isOwner: true);
}

class _Settings extends AlertSettingsNotifier {
  Map<String, dynamic>? saved;
  @override
  Future<AlertSettings> build() async => AlertSettings.fromJson({
    'thresholds': {
      'plant_drop_pct': 40,
      'yield_drop_pct': 25,
      'input_over_pct': 150,
      'budget_warn_pct': 90,
      'expiry_days': 30,
      'overdue_task_days': 1,
      'sensor_silent_hours': 6,
      'battery_low_pct': 20,
      'worker_owed_days': 7,
      'attendance_hour': 18,
      'solar_low_pct': 70,
    },
    'costs': {
      'energy_rate': 0,
      'fuel_rate': 0,
      'water_rate': 0,
      'machine_hours_per_year': 500,
      'overheads_share': false,
    },
    'defaults': {
      'thresholds': {'worker_owed_days': 7},
      'costs': {'machine_hours_per_year': 500},
    },
  });
  @override
  Future<void> save(Map<String, dynamic> body) async => saved = body;
}

Widget _app(Widget home, List<dynamic> overrides) => ProviderScope(
  overrides: [...overrides.cast()],
  child: MaterialApp(
    localizationsDelegates: AppLocalizations.localizationsDelegates,
    supportedLocales: AppLocalizations.supportedLocales,
    home: home,
  ),
);

Future<void> _pick(WidgetTester t, Key dropdown, String text) async {
  await t.ensureVisible(find.byKey(dropdown));
  await t.tap(find.byKey(dropdown));
  await t.pumpAndSettle();
  await t.tap(find.text(text).last);
  await t.pumpAndSettle();
}

void main() {
  setUpAll(() async {
    await LocalCache.initAt(Directory.systemTemp.createTempSync('lines').path);
    await LocalCache.putJson('sync:rows', {
      'farms': {
        'fa': {'id': 'fa', 'name': 'Home'},
        'fb': {'id': 'fb', 'name': 'Hill'},
      },
      'fields': {
        'f1': {'id': 'f1', 'name': 'F1', 'farm_id': 'fa'},
        'f9': {'id': 'f9', 'name': 'F9', 'farm_id': 'fb'},
      },
      'plots': {
        'p1': {'id': 'p1', 'name': 'P1', 'field_id': 'f1'},
        'p2': {'id': 'p2', 'name': 'P2', 'field_id': 'f1'},
      },
    });
  });

  testWidgets('a record carries extra places and its lines, without display labels', (t) async {
    t.view.physicalSize = const Size(412, 915);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.reset);
    final work = _Work();
    await t.pumpWidget(
      _app(const RecordForm(table: 'activities'), [
        workRepositoryProvider.overrideWithValue(work),
        farmRepositoryProvider.overrideWithValue(_Farm()),
        orgAccessProvider.overrideWith(_Owner.new),
      ]),
    );
    await t.pumpAndSettle();
    await _pick(t, const Key('record-place'), 'Home › F1 › P1');
    await _pick(t, const Key('record-type'), 'Weeding');

    // more places: only the same farm is offered (F1, P2 — not the Hill farm's F9)
    await t.tap(find.byKey(const Key('record-more-places')));
    await t.pumpAndSettle();
    expect(find.text('Hill › F9'), findsNothing);
    await t.tap(find.byKey(const Key('more-place-plot_id:p2')));
    await t.tap(find.byKey(const Key('more-places-ok')));
    await t.pumpAndSettle();
    expect(find.text('1 more places'), findsOneWidget);

    Future<void> line(String kind, String option, Map<String, String> values) async {
      await t.ensureVisible(find.byKey(Key('record-add-$kind')));
      await t.tap(find.byKey(Key('record-add-$kind')));
      await t.pumpAndSettle();
      await t.tap(find.byKey(const Key('line-option')));
      await t.pumpAndSettle();
      await t.tap(find.text(option).last);
      await t.pumpAndSettle();
      for (final e in values.entries) {
        await t.enterText(find.byKey(Key('line-${e.key}')), e.value);
      }
      await t.tap(find.byKey(const Key('line-ok')));
      await t.pumpAndSettle();
    }

    // a line without numbers is refused in the dialog
    await t.tap(find.byKey(const Key('record-add-labour')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('line-ok')));
    await t.pumpAndSettle();
    expect(find.byKey(const Key('line-ok')), findsOneWidget, reason: 'still open');
    await t.tap(find.text('Cancel'));
    await t.pumpAndSettle();

    await line('inputs', 'Urea', {'qty': '20'});
    await line('labour', 'Sita', {'hours': '4'});
    await line('machine', 'Tractor', {'hours': '2', 'fuel_l': '5'});
    expect(find.byKey(const Key('record-line-labour-0')), findsOneWidget);

    await t.tap(find.byKey(const Key('record-save')));
    await t.pumpAndSettle();
    final b = work.sent!;
    expect(b['plot_id'], 'p1');
    expect(b['targets'], [
      {'plot_id': 'p2'},
    ]);
    expect(b['inputs'], [
      {'item_id': 'i1', 'qty': 20, 'unit': 'kg'}, // the unit picker's default (the item's own unit)
    ]);
    expect(b['labour'], [
      {'person_id': 'w1', 'hours': 4},
    ]);
    expect(b['machine'], [
      {'asset_id': 'm1', 'hours': 2, 'fuel_l': 5},
    ]);
  });

  testWidgets('Alerts & costs saves thresholds and rates; reset fills the defaults', (t) async {
    t.view.physicalSize = const Size(412, 915);
    t.view.devicePixelRatio = 1;
    addTearDown(t.view.reset);
    final s = _Settings();
    await t.pumpWidget(
      _app(const AlertSettingsPage(), [
        alertSettingsProvider.overrideWith(() => s),
        orgAccessProvider.overrideWith(_Owner.new),
      ]),
    );
    await t.pumpAndSettle();
    final list = find.descendant(of: find.byType(ListView), matching: find.byType(Scrollable)).first;
    await t.enterText(find.byKey(const Key('setting-worker_owed_days')), '10');
    // the livestock thresholds (M12-B5) sit between: scroll, the list builds lazily
    await t.scrollUntilVisible(find.byKey(const Key('setting-fuel_rate')), 200, scrollable: list);
    await t.enterText(find.byKey(const Key('setting-fuel_rate')), '92,5');
    await t.scrollUntilVisible(find.byKey(const Key('setting-overheads_share')), 200, scrollable: list);
    await t.tap(find.byKey(const Key('setting-overheads_share')));
    await t.scrollUntilVisible(find.byKey(const Key('settings-save')), 200, scrollable: list);
    await t.tap(find.byKey(const Key('settings-save')));
    await t.pumpAndSettle();
    expect((s.saved!['thresholds'] as Map)['worker_owed_days'], 10);
    expect((s.saved!['thresholds'] as Map)['attendance_hour'], 18);
    expect((s.saved!['costs'] as Map)['fuel_rate'], 92.5);
    expect((s.saved!['costs'] as Map)['overheads_share'], true);
    t.state<ScaffoldMessengerState>(find.byType(ScaffoldMessenger)).removeCurrentSnackBar();
    await t.pumpAndSettle();

    await t.scrollUntilVisible(find.byKey(const Key('setting-worker_owed_days')), -200, scrollable: list);
    await t.enterText(find.byKey(const Key('setting-worker_owed_days')), '3');
    await t.scrollUntilVisible(find.byKey(const Key('settings-reset')), 200, scrollable: list);
    await t.ensureVisible(find.byKey(const Key('settings-reset')));
    await t.pumpAndSettle();
    await t.tap(find.byKey(const Key('settings-reset')));
    await t.pumpAndSettle();
    await t.scrollUntilVisible(find.byKey(const Key('setting-worker_owed_days')), -200, scrollable: list);
    expect(t.widget<TextField>(find.byKey(const Key('setting-worker_owed_days'))).controller!.text, '7');
  });
}
