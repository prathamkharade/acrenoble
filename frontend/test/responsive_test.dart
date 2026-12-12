// Every field-work screen at real device sizes (small phone → laptop), with large text and
// in Hindi: no overflow, nothing cut off, the main actions reachable. Flutter reports any
// RenderFlex overflow as an exception, which fails the test.
import 'dart:io';

import 'package:app/core/access/org_access.dart';
import 'package:app/core/format/area_units.dart';
import 'package:app/core/format/org_format.dart';
import 'package:app/core/network/api_client.dart';
import 'package:app/core/offline/outbox.dart';
import 'package:app/core/pagination/paged.dart';
import 'package:app/core/push/push.dart';
import 'package:app/core/storage/local_cache.dart';
import 'package:app/features/assets/data/assets_repository.dart';
import 'package:app/features/assets/presentation/asset_page.dart';
import 'package:app/features/assets/presentation/assets_page.dart';
import 'package:app/features/assets/presentation/device_page.dart';
import 'package:app/features/assets/presentation/ingest_keys_page.dart';
import 'package:app/features/assets/presentation/meter_page.dart';
import 'package:app/features/assets/presentation/vendor_connections_page.dart';
import 'package:app/features/auth/application/auth_controller.dart';
import 'package:app/features/auth/presentation/change_password_page.dart';
import 'package:app/features/auth/presentation/sign_in_page.dart';
import 'package:app/features/farm/data/farm_repository.dart';
import 'package:app/features/farm/domain/plot_grid.dart';
import 'package:app/features/farm/presentation/farm_map_page.dart';
import 'package:app/features/farm/presentation/farms_page.dart';
import 'package:app/features/farm/presentation/plant_page.dart';
import 'package:app/features/farm/presentation/plot_grid_page.dart';
import 'package:app/features/harvest/data/harvest_repository.dart';
import 'package:app/features/harvest/presentation/harvest_page.dart';
import 'package:app/features/harvest/presentation/lot_scan_page.dart';
import 'package:app/features/harvest/presentation/lot_trace_page.dart';
import 'package:app/features/harvest/presentation/recall_page.dart';
import 'package:app/features/harvest/presentation/sale_form_page.dart';
import 'package:app/features/harvest/presentation/sale_page.dart';
import 'package:app/features/insights/data/insights_repository.dart';
import 'package:app/features/insights/presentation/ask_page.dart';
import 'package:app/features/insights/presentation/insights_page.dart';
import 'package:app/features/ledger/data/ledger_repository.dart';
import 'package:app/features/ledger/presentation/account_ledger_page.dart';
import 'package:app/features/ledger/presentation/books_page.dart';
import 'package:app/features/livestock/presentation/animal_page.dart';
import 'package:app/features/livestock/presentation/group_page.dart';
import 'package:app/features/livestock/presentation/livestock_page.dart';
import 'package:app/features/livestock/presentation/livestock_specs.dart' show askWithdrawalReason;
import 'package:app/features/livestock/presentation/production.dart';
import 'package:app/features/loans/data/loans_repository.dart' hide Json;
import 'package:app/features/loans/presentation/loan_page.dart';
import 'package:app/features/loans/presentation/loans_page.dart';
import 'package:app/features/media/media_page.dart';
import 'package:app/features/money/data/money_repository.dart';
import 'package:app/features/money/presentation/money_page.dart';
import 'package:app/features/money/presentation/payment_form_page.dart';
import 'package:app/features/money/presentation/worker_page.dart';
import 'package:app/features/records/data/records_repository.dart';
import 'package:app/features/records/presentation/documents.dart' show InspectionPage;
import 'package:app/features/records/presentation/gate_page.dart';
import 'package:app/features/records/presentation/incident_page.dart'
    show IncidentPage, incidentDamageProvider, incidentProvider;
import 'package:app/features/records/presentation/records_page.dart';
import 'package:app/features/settings/alert_settings_page.dart';
import 'package:app/features/settings/notifications_page.dart';
import 'package:app/features/settings/settings_page.dart';
import 'package:app/features/stock/data/procurement_repository.dart' hide Json;
import 'package:app/features/stock/data/stock_repository.dart';
import 'package:app/features/stock/data/trips_repository.dart' hide Json;
import 'package:app/features/stock/presentation/approval_rules_page.dart';
import 'package:app/features/stock/presentation/approvals_page.dart';
import 'package:app/features/stock/presentation/item_page.dart';
import 'package:app/features/stock/presentation/procurement_forms.dart';
import 'package:app/features/stock/presentation/purchase_form_page.dart';
import 'package:app/features/stock/presentation/purchase_page.dart';
import 'package:app/features/stock/presentation/rfq_page.dart';
import 'package:app/features/stock/presentation/stock_page.dart';
import 'package:app/features/stock/presentation/trip_form_page.dart';
import 'package:app/features/stock/presentation/trip_page.dart';
import 'package:app/features/team/data/team_repository.dart';
import 'package:app/features/team/presentation/org_settings_dialog.dart';
import 'package:app/features/team/presentation/role_page.dart';
import 'package:app/features/team/presentation/team_page.dart';
import 'package:app/features/work/data/work_repository.dart';
import 'package:app/features/work/presentation/batch_page.dart';
import 'package:app/features/work/presentation/nursery_page.dart' show NurseryPage, nurseryBatchProvider;
import 'package:app/features/work/presentation/observation_page.dart';
import 'package:app/features/work/presentation/record_sheet.dart';
import 'package:app/features/work/presentation/schedule_form.dart';
import 'package:app/features/work/presentation/task_page.dart';
import 'package:app/features/work/presentation/today_page.dart';
import 'package:app/features/work/presentation/work_page.dart';
import 'package:app/l10n/gen/app_localizations.dart';
import 'package:app/shared/data/entity_api.dart';
import 'package:app/shared/widgets/paged_list_view.dart';
import 'package:app/shared/widgets/photo_strip.dart';
import 'package:app/shared/widgets/record_form.dart' as rf;
import 'package:cupertino_ui/cupertino_ui.dart' show GlobalCupertinoLocalizations;
import 'package:dio/dio.dart';
import 'package:flutter_dotenv/flutter_dotenv.dart';
import 'package:flutter_localizations/flutter_localizations.dart' show GlobalWidgetsLocalizations;
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:form_builder_validators/form_builder_validators.dart';
import 'package:material_ui/material_ui.dart';

import 'team_test.dart' show FakeTeam;

const _long = 'Spray the whole north orchard block against mango hopper before the rain';

/// The page's vertical list (a TabBarView is a horizontal Scrollable too).
final _vertical = find.byWidgetPredicate((w) => w is Scrollable && w.axisDirection == AxisDirection.down).first;

Map<String, dynamic> _animal(String id) => {
  'id': id,
  'tag': 'IN-27-0412-00${id.length}$id',
  'name': 'Lakshmi Gauri Kamdhenu $id',
  'sex': 'f',
  'status': 'pregnant',
  'version': 1,
  'farm_id': 'f1',
  'group_id': 'g1',
  'species_id': 's1',
  'born_on': '2019-03-01',
  'born_on_est': true,
  'last_weight_kg': 412.5,
  'sire_text': 'HF-AI-778 (Sabarmati semen station)',
  'dam_id': 'an9',
  'notes': _long,
  // M12-B2
  'milk_withheld': '2099-01-03',
  'meat_withheld': '2099-01-21',
  'expected_birth_on': '2099-05-01',
};

Map<String, dynamic> _group(String id) => {
  'id': id,
  'name': 'Milking herd north shed $_long',
  'kind': 'herd',
  'farm_id': 'f1',
  'species_id': 's1',
  'started_on': '2024-04-01',
  'animal_count': 24500,
  'notes': _long,
  'version': 1,
};

Map<String, dynamic> _task(String id, {Map<String, dynamic>? chem}) => {
  'id': id,
  'title': '$_long $id',
  'status': 'todo',
  'priority': 'urgent',
  'version': 1,
  'due_at': '2026-12-05T12:30:00Z',
  'overdue': true,
  'chem': ?chem,
};

class _Work extends WorkRepository {
  _Work() : super(Dio(), Outbox(Dio()));
  @override
  Future<TodayData> today() async => TodayData.fromJson({
    'date': '2026-12-06',
    'overdue': [_task('a1', chem: {'product_id': 'c1'}), _task('a2')],
    'due_today': [_task('a3')],
    'open_observations': 12,
  });
  @override
  Future<PageData<WorkRow>> list(String table, ListQuery q, String? cursor, {Map<String, String> extra = const {}}) async =>
      switch (table) {
        // M12-B2: doses due
        'animal_events' when q.filters['due'] == 'true' => PageData([
          for (var i = 1; i <= 6; i++)
            WorkRow({'id': 'd$i', 'kind': 'vaccination', 'animal_id': 'an$i', 'animal_tag': 'IN-27-0412-000$i',
              'item_name': 'Foot and mouth disease vaccine (Raksha Ovac) $_long', 'next_due_on': '2026-12-0$i',
              'date': '2026-06-0$i', 'version': 1}),
        ]),
        // M12-B1 follow-up
        'animals' => cursor == null
            ? PageData([for (var i = 1; i <= 12; i++) WorkRow(_animal('an$i'))], hasMore: true, nextCursor: 'c')
            : PageData([for (var i = 13; i <= 20; i++) WorkRow(_animal('an$i'))]),
        'production_records' => const PageData([]),
        'animal_groups' => PageData([WorkRow(_group('g1')), WorkRow({..._group('g2'), 'kind': 'flock', 'head_count': 24500})]),
        _ => PageData([WorkRow(_task('w1')), WorkRow({..._task('w2'), 'name': _long, 'kind': 'disease', 'date': '2026-12-06', 'severity': 4})]),
      };
  @override
  Future<List<Map<String, dynamic>>> pickOptions(String path) async => [
    {'id': 'o1', 'name': 'Option with a long name $_long', 'unit': 'kg'},
  ];
  // M10c-B6
  @override
  Future<WorkRow> get(String table, String id) async => WorkRow(switch (table) {
    'animals' => _animal(id),
    'animal_groups' => id == 'g2' ? {..._group(id), 'kind': 'flock', 'head_count': 24500} : _group(id),
    'crop_batches' => {'id': id, 'name': 'Mango 2026 $_long', 'status': 'harvesting', 'farm_id': 'f1', 'crop_id': 'cr1',
      'start_date': '2026-06-01', 'expected_harvest': '2027-04-30', 'year': 2026, 'version': 1},
    'observations' => {'id': id, 'kind': 'disease', 'date': '2026-12-06', 'severity': 3, 'count': 1234, 'open': true,
      'notes': _long, 'version': 1},
    'schedules' => {'id': id, 'title': 'Water $_long', 'type': 't-irr', 'rrule': {'freq': 'weekly', 'interval': 2, 'weekdays': [1, 4]},
      'next_run': '2026-12-08', 'active': true, 'version': 1},
    _ => {..._task(id), 'type': 't-irr', 'assignee_id': 'u1', 'notes': _long, 'cover_absence_id': 'ab1'},
  });
  @override
  Future<List<WorkRow>> children(String table, Map<String, String> filter, {String sort = '-date'}) async => [
    if (table == 'animal_events') ...[
      WorkRow({'id': 'ev1', 'kind': 'pregnancy_check', 'date': '2026-12-01', 'result': 'Pregnant, about 4 months', 'notes': _long, 'version': 1}),
      WorkRow({'id': 'ev3', 'kind': 'treatment', 'date': '2026-10-01', 'item_name': 'Oxytetracycline LA 20% $_long', 'qty': 20,
        'withdrawal_milk_until': '2026-10-04', 'withdrawal_meat_until': '2026-10-22', 'next_due_on': '2027-04-01', 'version': 1}),
      WorkRow({'id': 'ev2', 'kind': 'weight', 'date': '2026-11-01', 'measures': {'weight_kg': 412.5}, 'version': 1}),
    ] else if (table == 'production_records') ...[
      for (var i = 1; i <= 4; i++)
        WorkRow({'id': 'pr$i', 'product': 'milk', 'qty': 12.75, 'unit': 'l', 'date': '2026-12-0$i', 'session': 'am',
          'animal_tag': 'IN-27-0412-000$i', 'rejected': 0.5, 'withheld': i == 2, 'lot_code': 'L26120$i-001',
          'notes': _long, 'version': 1}),
    ] else if (table == 'grazing_moves') ...[
      for (var i = 1; i <= 4; i++)
        WorkRow({'id': 'gm$i', 'group_id': 'g1', 'place_name': 'North pasture behind the canal $_long', 'in_on': '2026-11-0$i',
          if (i > 1) 'out_on': '2026-11-1$i', 'head_count': 24500, 'version': 1}),
    ] else if (table == 'schedules') ...[
      WorkRow({'id': 'ra1', 'title': 'Morning ration $_long', 'active': false, 'version': 1, 'ration': [
        {'item_id': 'i1', 'qty': 2.5, 'unit': 'kg', 'per_head': true}, {'item_id': 'i2', 'qty': 12, 'per_head': true}]}),
    ] else if (table == 'activities') ...[
      for (var i = 1; i <= 4; i++)
        WorkRow({'id': 'fa$i', 'title': 'Give feed $_long', 'status': 'done', 'done_at': '2026-12-0${i}T06:30:00Z', 'version': 1}),
    ] else
      WorkRow({'id': 'st1', 'stage': 't-spray', 'date': '2026-12-01', 'condition': 3, 'version': 1}),
  ];
  // M12-B4
  @override
  Future<Map<String, dynamic>> groupFeed(String groupId) async => {
    'metrics': [
      {'key': 'feed_cost', 'value': 1234567.5, 'completeness': 0.5, 'missing': []},
      {'key': 'milk_l', 'value': 98765.25, 'completeness': 1, 'missing': []},
      {'key': 'feed_cost_per_litre', 'value': 12.5, 'completeness': 0.5, 'missing': [
        {'code': 'feed_cost_missing', 'label': '3 of 12 feed lines have no cost (not done yet, or no price for $_long)'},
      ]},
      // M12-B5 herd numbers
      {'key': 'milk_per_animal_day', 'value': 12345.678, 'unit': 'l', 'completeness': 1, 'missing': []},
      {'key': 'conception_rate', 'value': null, 'unit': '%', 'completeness': 0, 'missing': [
        {'code': 'no_services', 'label': 'No services (AI or bull) recorded in this period $_long'},
      ]},
      {'key': 'mortality_pct', 'value': 100, 'unit': '%', 'completeness': 1, 'missing': []},
      {'key': 'weight_gain', 'value': 9876543.21, 'unit': 'kg', 'completeness': 1, 'missing': []},
      {'key': 'fcr', 'value': null, 'unit': 'kg/kg', 'completeness': 0, 'missing': [
        {'code': 'no_weights', 'label': 'Weigh the animals (or a sample of the flock) at the start and end $_long'},
      ]},
    ],
  };
  @override
  Future<Map<String, dynamic>> animalNumbers(String animalId) async => {
    'metrics': [
      {'key': 'milk_per_day', 'value': 12345.678, 'unit': 'l', 'completeness': 1, 'missing': []},
      {'key': 'lactation_yield', 'value': 9876543.5, 'unit': 'l', 'completeness': 1, 'missing': []},
      {'key': 'days_in_milk', 'value': 9999, 'unit': 'days', 'completeness': 1, 'missing': []},
      {'key': 'calving_interval', 'value': null, 'unit': 'days', 'completeness': 0, 'missing': [
        {'code': 'one_birth', 'label': 'Needs two births or more $_long'},
      ]},
      {'key': 'conception_rate', 'value': 66.667, 'unit': '%', 'completeness': 1, 'missing': []},
    ],
  };
  @override
  Future<Map<String, dynamic>> pastures() async => {
    'items': [
      for (var i = 1; i <= 8; i++)
        {'kind': i.isEven ? 'field' : 'feature', 'id': 'pa$i', 'name': 'Pasture $i $_long', 'farm_id': 'f1',
          'farm_name': 'Sahyadri farm', 'on_now': i == 1 ? [{'group_id': 'g1', 'group_name': 'Milking herd $_long'}] : [],
          if (i > 2) 'rest_days': i * 7},
    ],
  };
  @override
  Future<Map<String, dynamic>> lines(String activityId) async => {
    'labour': [{'id': 'lb1', 'person_name': 'Ramachandran Subramanian $_long', 'hours': 8, 'units': 120}],
    'machine': [{'id': 'm1', 'asset_name': 'Mahindra 575 DI tractor', 'hours': 2.5, 'fuel_l': 6}],
    'resources': [],
  };
  @override
  Future<List<Map<String, dynamic>>> members() async => [{'id': 'u1', 'name': 'Ramachandran Subramanian (Field supervisor)'}];
}

class _Attachments extends AttachmentsRepository {
  _Attachments() : super(Dio());
  @override
  Future<List<Map<String, dynamic>>> list(String entity, String id) async => [
    {'id': 'at1', 'name': 'leaf.jpg', 'kind': 'image'},
  ];
}

class _AlertSettings extends AlertSettingsNotifier {
  @override
  Future<AlertSettings> build() async => AlertSettings.fromJson({
    'thresholds': {for (final k in thresholdKeys) k: 30},
    'costs': {for (final k in costKeys) k: 12.5, 'overheads_share': true},
    'defaults': <String, dynamic>{},
  });
}

class _Farm extends FarmRepository {
  _Farm() : super(Dio(), Outbox(Dio()));
  @override
  Future<List<Map<String, dynamic>>> lookups(String key) async => [
    {'id': 't-spray', 'code': 'spray', 'labels': {'en': 'Spray', 'hi': 'छिड़काव'}},
    {'id': 't-irr', 'code': 'irrigation', 'labels': {'en': 'Irrigation', 'hi': 'सिंचाई'}},
  ];
  @override
  Future<List<Map<String, dynamic>>> chemProducts() async => [
    {
      'id': 'c1',
      'name': 'Imidacloprid 17.8% SL extra long trade name for testing wrap',
      'attrs': {'phi_days': 7, 'rei_hours': 24, 'dose_max': 2, 'dose_unit': 'ml/l'},
    },
  ];
  @override
  Future<int> sync() async => 0;
  @override
  Future<PageData<Node>> listFarms(ListQuery q, String? cursor) async => PageData([
    Node({'id': 'f1', 'name': 'Home farm with a rather long name $_long', 'area_m2': 80937, 'place_text': 'Nashik'}),
  ]);
  @override
  Future<FarmLayout> layout(String farmId) async => FarmLayout.fromJson({
    'farm': {'id': 'f1', 'name': 'Home farm', 'canvas': {'w': 1000, 'h': 1000, 'grid': 10}, 'layout_version': 1},
    'blocks': [
      {'id': 'b1', 'name': 'North orchard block', 'area_m2': 30000},
      {'id': 'b2', 'name': 'B', 'area_m2': 1000},
    ],
    'fields': [{'id': 'fl1', 'block_id': 'b1', 'name': 'F1', 'area_m2': 8000}],
    'plots': [],
    'features': [],
  });
  @override
  Future<PackedGrid> plants(String plotId) async => _grid(40, 60);
  // M10c-B6
  @override
  Future<Map<String, dynamic>> plant(String id) async =>
      {'id': id, 'code': 'NO-B1-F1-P1-R02-004', 'status': 'alive', 'planted_on': '2019-07-15', 'health': 3};
  @override
  Future<Map<String, dynamic>> plantPage(String id) async => {
    'timeline': [
      {'kind': 'activity', 'id': 'e1', 'at': '2026-12-05T10:00:00Z', 'title': 'Prune $_long', 'status': 'done'},
      {'kind': 'observation', 'id': 'e2', 'at': '2026-12-01', 'obs_kind': 'disease', 'severity': 2},
      {'kind': 'stage', 'id': 'e3', 'at': '2026-11-20', 'condition': 3},
      {'kind': 'harvest', 'id': 'e4', 'at': '2026-05-02', 'code': 'L260502-001-12', 'qty': 123.5, 'unit': 'kg'},
    ],
    'seasons': [
      {'season': '2026-kharif', 'kg': 123.5},
      {'season': '2025-kharif', 'kg': 98765.25},
    ],
  };
  @override
  Future<Map<String, dynamic>> plantYoY(String id) async => {
    'years': [
      for (var y = 2022; y <= 2026; y++)
        {'year': y, 'metrics': [{'key': 'yield_kg', 'value': y == 2023 ? null : (y - 2020) * 31.5}]},
    ],
  };
  @override
  Future<Map<String, dynamic>> plantStats(String plotId) async => {'ids': <String>[], 'yield_kg': [], 'days_since_done': []};
  @override
  Future<List<Map<String, dynamic>>> catalog(String kind) async => [
    {'id': kind == 'crop' ? 'cr1' : 'v1', 'name': '$kind with a long name $_long'},
  ];
  @override
  Future<Map<String, String>> varietyNames() async => {'v1': 'Alphonso (Hapus) $_long'};
}

PackedGrid _grid(int rows, int perRow) {
  final n = rows * perRow;
  return PackedGrid.fromJson({
    'plot_id': 'p1',
    'plants_version': 1,
    'layout': {'rows': rows, 'per_row': perRow, 'code_prefix': 'B1-F1-P1', 'stagger': false},
    'ids': [for (var i = 0; i < n; i++) 'id$i'],
    'row': [for (var r = 1; r <= rows; r++) for (var p = 1; p <= perRow; p++) r],
    'pos': [for (var r = 1; r <= rows; r++) for (var p = 1; p <= perRow; p++) p],
    'kind': List.filled(n, 0),
    'status': List.filled(n, 0),
    'health': List.filled(n, -1),
    'variety': [for (var i = 0; i < n; i++) i.isEven ? 0 : -1],
    'varieties': <String>['v1'],
    'flagged': <int>[],
  });
}

class _Stock extends StockRepository {
  _Stock() : super(Dio());
  @override
  Future<PageData<StockRow>> list(String path, ListQuery q, String? cursor, {Map<String, String> extra = const {}}) async =>
      PageData(switch (path) {
        '/v1/items' => [StockRow({'id': 'i1', 'name': '$_long item', 'unit': 'kg', 'balance': 123456.75, 'low': true})],
        '/v1/stock-moves' => [
          StockRow({'id': 'm1', 'kind': 'transfer', 'qty': -1234.5, 'date': '2026-12-06', 'store_name': 'Main store near the pump house',
            'entered_qty': 12.345, 'entered_unit': 'quintal', 'notes': _long}),
          StockRow({'id': 'm2', 'kind': 'purchase_in', 'qty': 123456.75, 'date': '2026-12-05'}),
        ],
        '/v1/parties' => [
          StockRow({'id': 'pa1', 'name': 'Shri Ganesh Agro Kendra and Fertiliser Depot', 'kind': 'labour_contractor',
            'contact_name': 'Rameshwar Prasad Vishwakarma', 'version': 1}),
          StockRow({'id': 'pa2', 'name': _supLong, 'kind': 'supplier', 'version': 1,
            'score': {'score': 3.85, 'reviews': 12, 'on_time': 3.5, 'quality': 4, 'price': 4.25}}),
        ],
        '/v1/purchase-requests' => [StockRow(_requestRow)],
        '/v1/trips' => [StockRow(_tripRow())],
        '/v1/rfqs' => [
          StockRow({'id': 'rf1', 'no': 'RFQ26-0012', 'title': 'Fertiliser and seed for the rabi season on the east block',
            'status': 'open', 'due_on': '2026-12-20', 'lines': 12, 'parties': 7, 'quotes': 5}),
        ],
        '/v1/features' => [StockRow({'id': 'st1', 'name': 'Main store near the pump house'}), StockRow({'id': 'st2', 'name': 'Cold store'})],
        '/v1/approval-rules' => [
          StockRow({'id': 'r1', 'kind': 'chemical_application', 'min_amount': 1234567.5, 'approver_role_id': 'ro1', 'enabled': false, 'version': 1}),
        ],
        '/v1/org/roles' => [StockRow({'id': 'ro1', 'name': _longRole})],
        '/v1/purchases' => [
          StockRow({'id': 'p1', 'party_name': 'Shri Ganesh Agro Kendra and Fertiliser Depot', 'date': '2026-12-06', 'status': 'approved', 'total': 1234567.5, 'lines': [{}, {}]}),
          StockRow({'id': 'p2', 'po_no': 'PO26-0123', 'party_name': _supLong, 'date': '2026-12-06', 'status': 'ordered', 'total': 98765432.5,
            'lines': [{}, {}], 'receipts': [{}]}),
        ],
        _ => [StockRow({'id': 'ap1', 'summary': 'Purchase of 12 line(s) $_long', 'requester_name': 'Sanjay Kumar Patil', 'amount': 1234567.5})],
      });
  @override
  Future<StockRow> get(String path) async => path.startsWith('/v1/purchases/')
      ? StockRow({'id': 'p1', 'party_id': 'pa1', 'invoice_no': 'INV-2026-12345', 'is_asset': true, 'version': 2, 'lines': [
          {'item_id': 'i1', 'qty': 1234.5, 'price': 1234567.5, 'tax_pct': 18},
        ]})
      : StockRow({'id': 'i1', 'name': '$_long item', 'unit': 'kg', 'balance': 123456.75, 'low': true, 'stores': [
          {'store_id': 'st1', 'store_name': 'Main store near the pump house', 'balance': 123456.75},
          {'store_id': null, 'store_name': null, 'balance': -12.5},
        ]});
}

class _Money extends MoneyRepository {
  _Money() : super(Dio(), Outbox(Dio()));
  static final _person = MoneyRow({'id': 'w1', 'name': 'Rameshwar Prasad Vishwakarma', 'type': 'seasonal', 'balance': -1234567.5,
    'wage_type': 'daily', 'wage_rate': 1234.5, 'version': 1, 'phone': '+91 98765 43210', 'joined_on': '2026-01-15'});
  @override
  Future<PageData<MoneyRow>> list(String path, ListQuery q, String? cursor, {Map<String, String> extra = const {}}) async =>
      PageData(switch (path) {
        '/v1/people' => [_person, MoneyRow({'id': 'w2', 'name': 'Sita', 'type': 'daily', 'balance': 3000})],
        '/v1/worker-ledger' => [
          MoneyRow({'id': 'e1', 'kind': 'wage_earned', 'date': '2026-12-06', 'amount': 1234567.5, 'effect': -1234567.5, 'status': 'posted'}),
          MoneyRow({'id': 'e2', 'kind': 'advance', 'date': '2026-12-05', 'amount': 5000, 'effect': 5000, 'status': 'pending'}),
          MoneyRow({'id': 'e3', 'kind': 'repayment', 'date': '2026-12-04', 'amount': 2000, 'effect': -2000, 'status': 'posted',
            'reversed_by': 'e4', 'settled_by': 'e5'}),
        ],
        '/v1/attendance' => [MoneyRow({'id': 'a1', 'person_id': 'w1', 'status': 'half'})],
        '/v1/payments' => [
          MoneyRow({'id': 'pay1', 'party_name': 'Shri Ganesh Agro Kendra and Fertiliser Depot', 'direction': 'out', 'method': 'cheque',
            'amount': 1234567.5, 'date': '2026-12-06', 'status': 'pending', 'allocations': [{}, {}]}),
        ],
        '/v1/budgets' => [
          MoneyRow({'id': 'bu1', 'name': 'Kharif fertiliser and spray budget north', 'period_from': '2026-06-01', 'period_to': '2026-10-31',
            'amount': 1234567.5, 'actual': 2345678.25, 'version': 1}),
        ],
        _ => [MoneyRow({'id': 'x1', 'date': '2026-12-06', 'category': 'c1', 'amount': 1234567.5, 'status': 'pending', 'notes': _long})],
      });
  @override
  Future<MoneyRow> get(String path) async => _person;
  @override
  Future<Map<String, dynamic>> getJson(String path, [Map<String, dynamic>? params]) async => switch (path) {
    '/v1/parties' => {'items': [{'id': 'pa1', 'name': 'Shri Ganesh Agro Kendra and Fertiliser Depot, Nashik'}]},
    '/v1/payments/pay1' => {'id': 'pay1', 'party_id': 'pa1', 'direction': 'out', 'amount': 1234567.5, 'method': 'upi', 'version': 1,
      'allocations': [{'purchase_id': 'p1', 'amount': 1000000}]},
    '/v1/purchases' => {'items': [{'id': 'p1', 'date': '2026-12-06', 'invoice_no': 'INV-2026-12345', 'status': 'received', 'total': 1234567.5, 'paid': 0}]},
    '/v1/sales' => {'items': [{'id': 's1', 'date': '2026-12-05', 'status': 'confirmed', 'total': 234567.5, 'paid': 0}]},
    '/v1/payables' => {'items': [{'party_name': 'Shri Ganesh Agro Kendra and Fertiliser Depot', 'owed': 1234567.5, 'purchases': 12, 'oldest_date': '2026-01-05'}]},
    _ => {'items': [{'party_name': '', 'owed': 1234.5, 'sales': 1, 'oldest_date': '2026-11-05'}]},
  };
  @override
  Future<List<MoneyLookup>> lookups(String list, String lang) async => const [MoneyLookup('c1', 'Machine hire and transport')];
}

class _Insights extends InsightsRepository {
  _Insights() : super(Dio());
  static Map<String, dynamic> _m(num? v, {double c = 1, List<Map<String, dynamic>> missing = const []}) =>
      {'value': v, 'unit': '', 'completeness': c, 'missing': missing};
  @override
  Future<List<Map<String, dynamic>>> summary() async => [
    {'id': 'b1', 'name': 'Alphonso mango main season, north orchard blocks', 'crop': 'Mango Alphonso (Hapus)', 'status': 'active',
      'metrics': {'yield_kg': _m(1234567.5), 'yield_per_acre': _m(null, c: 0, missing: [
        {'code': 'area_missing', 'entity': 'field', 'id': 'f1', 'label': 'Area of Field North orchard terrace block 12 not entered'},
      ]), 'cost_per_kg': _m(12.5), 'revenue_per_kg': _m(65.25), 'profit': _m(-1234567.5, c: 0.5)}},
    {'id': 'b2', 'name': 'Onion', 'crop': 'Onion', 'status': 'planned', 'metrics': <String, dynamic>{}},
  ];
  @override
  Future<List<Map<String, dynamic>>> alerts() async => [
    {'id': 'a1', 'rule': 'budget', 'severity': 'high', 'status': 'open', 'version': 1,
      'title': 'Alphonso mango main season, north orchard blocks: over budget'},
    {'id': 'a2', 'rule': 'stock_low', 'severity': 'medium', 'status': 'ack', 'version': 2, 'title': 'Urea: below minimum stock'},
  ];
  @override
  Future<List<Map<String, dynamic>>> search(String q) async => [
    {'entity': 'field', 'id': 'f1', 'title': 'North orchard terrace block 12', 'subtitle': 'Home farm', 'path': '/farm/x'},
  ];
}

class _Assets extends AssetsRepository {
  _Assets() : super(Dio(), Outbox(Dio()));
  @override
  Future<PageData<AssetRow>> list(String path, ListQuery q, String? cursor) async => PageData(switch (path) {
    '/v1/assets' => [
      AssetRow({'id': 'as1', 'name': 'Mahindra Arjun Novo 605 DI-i with front loader', 'hour_meter': 12345.5,
        'service_due': true, 'status': 'in_repair', 'version': 1}),
    ],
    '/v1/devices' => [
      AssetRow({'id': 'd1', 'name': '$_long soil probe', 'ext_id': '70b3d57ed0000001', 'silent': true,
        'last_seen': '2026-12-06T06:00:00Z', 'battery': 12, 'model': {'model': 'Soil moisture + temperature + EC, 2 depths'},
        'meters': [
          {'metric_key': 'moisture_15', 'name': '$_long soil probe · Moisture 15 cm', 'unit': '%', 'last_value': 9.5, 'alert_min': 15},
          {'metric_key': 'ec_15', 'name': 'Soil EC', 'unit': 'dS/m', 'last_value': 1.25, 'alert_min': 0.2, 'alert_max': 4},
        ]}),
      AssetRow({'id': 'd2', 'name': 'Tank', 'ext_id': 'b0000000000000aa', 'silent': false, 'last_seen': '2026-12-06T06:00:00Z',
        'battery': 88, 'model': {'model': 'Tank level (ultrasonic)'}, 'meters': []}),
      AssetRow({'id': 'd3', 'name': 'Borewell pump', 'ext_id': 'a840410000000001', 'silent': false,
        'last_seen': '2026-12-06T06:00:00Z', 'model': {'model': 'Pump controller (starter relay + power, mains)', 'actuator': true},
        'meters': [
          {'metric_key': 'state', 'name': 'Borewell pump · Pump running', 'unit': 'on', 'last_value': 0},
        ]}),
    ],
    _ => [
      AssetRow({'id': 'm1', 'name': '$_long pump electricity meter', 'unit': 'kWh', 'last_value': 123456.7,
        'last_ts': '2026-12-06T06:00:00Z'}),
    ],
  });
  @override
  Future<Map<String, dynamic>> weather() async => {
    'farm_id': 'f1',
    'days': [
      {'date': '2026-12-06', 'tmin': 21.5, 'tmax': 33, 'rain_mm': 12.5, 'source': 'manual'},
      {'date': '2026-12-05', 'tmin': 20, 'tmax': 32, 'rain_mm': 0, 'source': 'api'},
    ],
    'forecast': [
      {'date': '2026-12-06'},
      {'date': '2026-12-07', 'tmin': 22, 'tmax': 34, 'rain_mm': 3, 'summary': 'Expect a day of partly cloudy with rain'},
    ],
  };
  @override
  Future<List<AssetOption>> lookups(String list, String lang) async => const [AssetOption('t1', 'Tractor (4-wheel, above 40 HP)')];
  @override
  Future<List<AssetOption>> sensorModels() async =>
      const [AssetOption('sm1', 'Generic · Drip line pressure + inline EC/pH with a long vendor model name')];
  @override
  Future<Map<String, dynamic>> createDevice(String modelId, String extId, String name) async =>
      {'id': 'd9', 'token': 'dv_${'x' * 32}'};
  @override
  Future<Map<String, dynamic>> deviceCommands(String deviceId) async => {
    'commands': [
      {'key': 'start', 'label': 'Start pump', 'duration': true},
      {'key': 'stop', 'label': 'Stop pump', 'safe': true},
    ],
    'checks': [
      {'interlock_id': 'i1', 'name': '$_long tank level must be above 50 cm', 'ok': false, 'reason': 'no_recent_reading'},
      {'interlock_id': 'i2', 'name': 'Dry run', 'ok': true},
    ],
    'items': [
      {'id': 'c1', 'command': 'stop', 'status': 'acked', 'source': 'interlock', 'reason': 'Interlock: Tank empty (reading 25)'},
      {'id': 'c2', 'command': 'start', 'status': 'blocked', 'source': 'user', 'reason': 'Blocked by interlock: $_long tank level'},
    ],
  };
  @override
  Future<Map<String, dynamic>> requestCommand(String deviceId, String command, int? minutes) async =>
      {'id': 'c9', 'status': 'pending'};
  @override
  Future<Map<String, dynamic>> confirmCommand(String id) async => {'id': id, 'status': 'queued'};
  @override
  Future<void> cancelCommand(String id) async {}
}

class _Records extends RecordsRepository {
  _Records() : super(Dio(), Outbox(Dio()));
  @override
  Future<PageData<RecordRow>> list(String path, ListQuery q, String? cursor) async => PageData(switch (path) {
    '/v1/absences' => [
      RecordRow({'id': 'ab1', 'user_name': 'Ramachandran Subramanian', 'from_date': '2026-12-08', 'to_date': '2026-12-12',
        'cover_name': 'Sitalakshmi Venkataraman', 'version': 1}),
    ],
    '/v1/documents' => [
      RecordRow({'id': 'd1', 'title': '$_long 7/12 land record extract', 'expires_on': '2026-01-01', 'version': 1}),
    ],
    '/v1/incidents' => [
      RecordRow({'id': 'i1', 'kind': 'outbreak', 'severity': 'critical', 'date': '2026-12-06',
        'description': 'Fruit fly outbreak across the north orchard terraces after unseasonal rain', 'version': 1}),
    ],
    '/v1/waste-records' => [
      RecordRow({'id': 'w1', 'qty': 1250.5, 'unit': 'kg', 'date': '2026-12-06', 'flagged': true, 'version': 1}),
    ],
    _ => [
      RecordRow({'id': 'k1', 'kind': 'sop', 'title': '$_long spray safety', 'body': 'Gloves, mask, boots.', 'version': 1}),
    ],
  });
  @override
  Future<List<RecordOption>> members() async => const [RecordOption('u1', 'Ramachandran Subramanian (Field supervisor)')];
  @override
  Future<List<Map<String, dynamic>>> incidentSuggestions() async => [
    {'farm_id': 'f1', 'farm_name': 'Home farm with a rather long name $_long', 'date': '2026-12-05', 'kind': 'flood',
      'severity': 'high', 'reasons': ['heavy_rain', 'gale'], 'rain_mm': 212.5, 'wind': 18},
  ];
  @override
  Future<List<RecordOption>> lookups(String list, String lang) async => const [RecordOption('v1', 'Empty chemical containers (triple rinsed)')];
}

class _Harvest extends HarvestRepository {
  _Harvest() : super(Dio(), Outbox(Dio()));
  @override
  Future<PageData<HarvestRow>> list(String path, ListQuery q, String? cursor) async => PageData(switch (path) {
    '/v1/lots' => [
      HarvestRow({'id': 'l1', 'farm_id': 'f1', 'code': 'L261206-001-12', 'crop_name': 'Mango Alphonso (Hapus)', 'date': '2026-12-06',
        'crop_id': 'c1', 'qty': 1234567.5, 'qty_left': 123456.25, 'unit': 'quintal', 'status': 'part_sold'}),
    ],
    _ => [
      HarvestRow({'id': 's1', 'party_name': 'Shri Ganesh Fruit Commission Agents, Vashi APMC', 'date': '2026-12-06',
        'status': 'pending', 'total': 1234567.5,
        'lines': [{'lot_code': 'L261206-001-12', 'qty': 1234.5, 'unit': 'quintal'}, {'lot_code': 'L261206-002', 'qty': 12, 'unit': 'kg'}]}),
    ],
  });
  @override
  Future<List<HarvestOption>> grades(String lang) async => const [HarvestOption('g1', 'Export grade A (premium, 250 g and above)')];
  @override
  Future<List<HarvestOption>> parties(String kind) async => const [HarvestOption('t1', 'Speed Roadways Goods Transport Co.')];
  @override
  Future<List<HarvestOption>> stores() async => const [HarvestOption('st1', 'Main store near the pump house')];
  @override
  Future<Map<String, dynamic>> getJson(String path, [Map<String, dynamic>? params]) async => path.startsWith('/v1/recall')
      ? {
          'in_store': 1234567.5,
          'lots': [
            {'id': 'l1', 'code': 'L261206-001-12', 'date': '2026-12-06', 'qty': 1234567.5, 'qty_left': 1234.5, 'unit': 'quintal', 'status': 'in_store'},
          ],
          'buyers': [
            {'party_id': 'p1', 'party_name': 'Shri Ganesh Fruit Commission Agents, Vashi APMC', 'qty': 1234567.5, 'sales': [
              {'sale_id': 's1', 'lot_code': 'L261206-001-12', 'date': '2026-12-06', 'qty': 1234567.5},
            ]},
          ],
        }
      : path == '/v1/sale-complaints'
      ? {'items': [{'id': 'k1', 'kind': 'residue', 'status': 'open', 'date': '2026-12-07', 'lot_code': 'L261206-001-12', 'details': _long, 'version': 1}]}
      : {'id': 's1', 'party_name': 'Shri Ganesh Fruit Commission Agents, Vashi APMC', 'date': '2026-12-06', 'status': 'confirmed',
          'invoice_no': 'INV-2026-12345', 'total': 1234567.5, 'discount': 1234.5, 'returned': 500, 'paid': 1000,
          'transporter_name': 'Speed Roadways Goods Transport Co.', 'vehicle_no': 'MH15AB1234', 'freight': 12345, 'freight_by': 'buyer',
          'lines': [
            {'id': 'sl1', 'lot_id': 'l1', 'lot_code': 'L261206-001-12', 'qty': 1234.5, 'unit': 'quintal', 'price': 12345.5, 'amount': 15240019.75,
              'crop_name': 'Mango Alphonso (Hapus)'},
          ],
          'returns': [{'date': '2026-12-07', 'qty': 12.5, 'credit': 500, 'restock': false, 'reason': _long}]};
  @override
  Future<List<HarvestOption>> buyers() async =>
      const [HarvestOption('b1', 'Shri Ganesh Fruit Commission Agents, Vashi APMC, Navi Mumbai')];
  @override
  Future<List<HarvestRow>> sellableLots() async => (await list('/v1/lots', const ListQuery(), null)).items;
  @override
  Future<Map<String, dynamic>> trace(String lotId) async => {
    'lot': {'id': 'l0', 'farm_id': 'f1', 'code': 'L261206-001-12', 'date': '2026-12-06', 'qty': 1234567.5, 'qty_left': 123456.25, 'unit': 'quintal',
      'status': 'part_sold'},
    'crop_batch': {'name': 'Mango 2026 north orchard', 'crop_name': 'Mango'},
    'sources': [
      {'label': 'North orchard / B1 / F1 / P1 / B1-F1-P1-R02-004', 'plant_id': 'x', 'qty': 40},
      {'label': 'North orchard / B1 / F1 / P2', 'plot_id': 'y'},
    ],
    'parents': [{'code': 'L261206-001'}],
    'chemicals': [
      {'activity_id': 'c1', 'product': 'Imidacloprid 17.8% SL $_long', 'sprayed_on': '2026-12-04', 'phi_days': 7,
        'safe_from': '2026-12-11', 'within_phi': true, 'place': 'North orchard / B1 / F1', 'applicator': 'Rameshwar Prasad Vishwakarma'},
    ],
    'people': [{'name': 'Rameshwar Prasad Vishwakarma', 'roles': ['applied_chemical', 'harvested', 'recorded_lot']}],
    'children': [],
    'sales': [{'party_name': 'Shri Ganesh Fruit Commission Agents', 'date': '2026-12-06', 'lot_code': 'L261206-001-12',
      'qty': 1234.5, 'unit': 'quintal', 'status': 'confirmed'}],
  };
}

class _Format extends OrgFormatController {
  @override
  Future<OrgFormat> build() async => const OrgFormat();
}

class _Prefs extends NotifyPrefsNotifier {
  @override
  Future<NotifyPrefs> build() async => const NotifyPrefs(alerts: true, digest: false, tasks: true, serverOn: false);
}

class _SignedInOwner extends AuthController {
  @override
  AuthState build() => const AuthSignedIn(User(id: 'u1', username: 'ramachandran.subramanian', name: 'Ramachandran Subramanian', orgId: 'o1'));
}

/// Answers the few pages that call the API directly (Settings consents, Files).
Dio _fakeDio() {
  final d = Dio(BaseOptions(baseUrl: 'http://test'));
  d.interceptors.add(InterceptorsWrapper(onRequest: (o, h) {
    final data = switch (o.path) {
      '/v1/me/consents' => {'consents': {'marketing': true, 'analytics': false, 'crash_reports': true}},
      '/v1/media' => {'items': [
        {'id': 'md1', 'original_name': 'Soil test report north orchard $_long.pdf', 'kind': 'document', 'status': 'ready',
          'size_bytes': 12345678, 'stored_bytes': 2345678},
        {'id': 'md2', 'original_name': 'leaf.jpg', 'kind': 'image', 'status': 'processing'},
      ], 'next_cursor': null, 'has_more': false},
      _ => <String, dynamic>{},
    };
    h.resolve(Response(requestOptions: o, statusCode: 200, data: data));
  }));
  return d;
}

class _NoPush extends PushController {
  @override
  String? build() => null;
}

class _Owner extends OrgAccessController {
  @override
  Future<OrgAccess> build() async => const OrgAccess(isOwner: true);
}

const _sizes = <String, Size>{
  'small phone 320×568': Size(320, 568),
  'phone 360×800': Size(360, 800),
  'large phone 412×915': Size(412, 915),
  'phone landscape 800×360': Size(800, 360),
  'tablet 800×1280': Size(800, 1280),
  'small phone landscape 568×320': Size(568, 320),
  'tablet landscape 1280×800': Size(1280, 800),
  'laptop 1366×768': Size(1366, 768),
  'desktop 1920×1080': Size(1920, 1080),
};

// M13-B1: the books, with long account names and large amounts
const _acctLong = 'Workers: advances less wages due (seasonal pickers, contract gang)';
Map<String, dynamic> _acct(String id, String code, String name, String type, num bal, {String? key}) => {
  'id': id, 'account_id': id, 'code': code, 'name': name, 'type': type, 'system_key': key, 'active': true, 'version': 1,
  'balance': bal, 'debit': bal > 0 ? bal : 0, 'credit': bal < 0 ? -bal : 0,
};
final _accts = [
  _acct('a1', '1100', 'Cash in hand', 'asset', 125000.5, key: 'cash'),
  _acct('a2', '1400', _acctLong, 'asset', 98765432.25, key: 'workers'),
  _acct('a3', '2100', 'Payables (suppliers)', 'liability', 1234567.0, key: 'ap'),
  _acct('a4', '3100', "Owner's capital", 'equity', 500000, key: 'capital'),
  _acct('a5', '4100', 'Sales of produce', 'income', 2750000, key: 'sales'),
  _acct('a6', '6001', 'Diesel and lubricants for the tractor and pump sets', 'expense', 84000),
];
List<Map<String, dynamic>> _lines(int n) => [
  for (var i = 0; i < n; i++)
    {'entry_id': 'e$i', 'no': 'J26-0000$i', 'date': '2026-11-${(i % 28 + 1).toString().padLeft(2, '0')}',
     'narration': 'Purchase received INV-2026-11-$i from a supplier with a long name', 'source_entity': 'purchases',
     'source_id': 'p$i', 'debit': i.isEven ? 123456.78 : 0, 'credit': i.isOdd ? 98765.43 : 0, 'balance': 1234567.89 - i,
     'party_name': 'Shri Ganesh Agro Kendra and Fertiliser Depot', 'person_name': null},
];
Map<String, dynamic> _book(String id) =>
    {'account': _accts.first, 'opening': 1000, 'closing': 1234567.89, 'lines': _lines(6), 'total_debit': 1, 'total_credit': 2};

class _Ledger extends LedgerRepository {
  _Ledger() : super(Dio());
  @override
  Future<List<Json>> accounts() async => _accts;
  @override
  Future<List<Json>> periods() async => [
    {'id': 'fp1', 'name': 'FY 2026-27', 'from_on': '2026-04-01', 'to_on': '2027-03-31', 'locked_at': null, 'version': 1},
    {'id': 'fp2', 'name': 'FY 2025-26', 'from_on': '2025-04-01', 'to_on': '2026-03-31', 'locked_at': '2026-05-10T10:00:00Z', 'version': 2},
  ];
  @override
  Future<PageData<Json>> journals(ListQuery q, String? cursor) async => PageData([
    for (var i = 0; i < 6; i++)
      {'id': 'j$i', 'no': 'J26-0000$i', 'date': '2026-11-0${i + 1}', 'narration': 'Owner puts money in for the new borewell and pump',
       'source_entity': i == 0 ? 'journal' : 'sales', 'status': i == 1 ? 'pending' : 'posted', 'amount': 1234567.5,
       'reverses': null, 'reversed_by': null},
  ]);
  @override
  Future<Json> journal(String id) async => {
    'id': id, 'no': 'J26-00000', 'date': '2026-11-01', 'narration': 'Owner puts money in for the new borewell and pump',
    'source_entity': 'journal', 'status': 'posted', 'reverses': null, 'reversed_by': null,
    'lines': [
      {'account_code': '1110', 'account_name': 'Bank and UPI', 'debit': 1234567.5, 'credit': 0, 'party_name': null, 'memo': ''},
      {'account_code': '3100', 'account_name': _acctLong, 'debit': 0, 'credit': 1234567.5,
       'party_name': 'Shri Ganesh Agro Kendra and Fertiliser Depot', 'memo': 'capital'},
    ],
  };
  @override
  Future<Json> report(String name, {String? from, String? to}) async => switch (name) {
    'trial-balance' => {
      'rows': [for (final a in _accts) {...a, 'closing_debit': a['debit'], 'closing_credit': a['credit']}],
      'total_debit': 99999999.75, 'total_credit': 99999999.75, 'difference': 0,
    },
    'profit-loss' => {
      'income': [_accts[4]], 'expenses': [_accts[5]], 'total_income': 2750000, 'total_expenses': 84000, 'net_profit': -2666000,
    },
    'balance-sheet' => {
      'assets': _accts.sublist(0, 2), 'liabilities': [_accts[2]], 'equity': [_accts[3]], 'profit_to_date': 2666000,
      'total_assets': 98890432.75, 'total_liabilities': 1234567, 'total_equity': 3166000, 'difference': 12.5,
    },
    'cash-book' => {'books': [_book('a1'), _book('a2')]},
    _ => _book('a1'),
  };
}

// M13-B3: procurement, long names and large amounts
const _supLong = 'Maharashtra Agro Industries Development Corporation Fertiliser Depot';
const _requestRow = {
  'id': 'pr1', 'no': 'PR26-0042', 'status': 'open', 'need_by': '2026-12-20', 'requested_by_name': 'Kamlabai Shankarrao Deshmukh',
  'notes': 'Top dressing for the cotton on plots 3 to 7', 'version': 1,
  'lines': [
    {'item_id': 'i1', 'item_name': 'Urea 46 % neem coated fertiliser in 45 kg bags', 'qty': 12345.5, 'unit': 'kg', 'note': 'Before the rain'},
    {'item_id': 'i1', 'item_name': 'DAP 18:46:0', 'qty': 250, 'unit': 'kg', 'note': ''},
  ],
};
Map<String, dynamic> _rfqRow() => {
  'id': 'rf1', 'no': 'RFQ26-0012', 'title': 'Fertiliser and seed for the rabi season on the east block', 'status': 'open',
  'due_on': '2026-12-20', 'request_no': 'PR26-0042', 'version': 3, 'notes': '',
  'lines': [
    for (var i = 0; i < 3; i++)
      {'id': 'rl$i', 'item_id': 'i1', 'item_name': 'Urea 46 % neem coated fertiliser in 45 kg bags $i', 'unit': 'kg', 'qty': 12345.5,
       'best_quote_id': 'q0', 'awarded_quote_id': null},
  ],
  'parties': [
    for (var i = 0; i < 3; i++) {'party_id': 'pa$i', 'name': '$_supLong $i', 'quoted': i < 2, 'score': {'score': 3.85, 'reviews': 12}},
  ],
  'quotes': [
    for (var i = 0; i < 3; i++)
      {'id': 'q$i', 'party_id': 'pa$i', 'party_name': '$_supLong $i', 'quoted_on': '2026-12-08', 'valid_until': '2026-12-31',
       'delivery_days': 14, 'terms': '30 days credit, delivery at the farm gate', 'freight': 12345.5, 'landed_total': 98765432.25,
       'status': 'received', 'version': 1, 'expired': i == 2, 'complete': true, 'lowest': i == 0,
       'lines': [
         for (var k = 0; k < 3; k++)
           {'rfq_line_id': 'rl$k', 'price': 1234.5, 'tax_pct': 18, 'freight_share': 4115.17, 'line_landed': 32921810.75,
            'landed_unit': 2666.7123 + i, 'best': i == 0, 'awarded': false},
       ]},
  ],
  'purchases': [
    {'id': 'p2', 'po_no': 'PO26-0123', 'status': 'ordered', 'party_name': _supLong},
  ],
};
Map<String, dynamic> _poRow() => {
  'id': 'p2', 'po_no': 'PO26-0123', 'party_id': 'pa2', 'party_name': _supLong, 'party_gstin': '27AAAAA0000A1Z5', 'date': '2026-12-06',
  'ordered_on': '2026-12-06', 'expected_on': '2026-12-20', 'status': 'ordered', 'total': 98765432.5, 'is_asset': false, 'version': 4,
  'rfq': {'id': 'rf1', 'no': 'RFQ26-0012', 'delivery_days': 14, 'terms': '30 days credit'},
  'lines': [
    for (var i = 0; i < 3; i++)
      {'id': 'pl$i', 'item_id': 'i1', 'item_name': 'Urea 46 % neem coated fertiliser in 45 kg bags $i', 'unit': 'kg', 'qty': 12345.5,
       'price': 1234.5, 'tax_pct': 18, 'freight': 4115.17, 'received': 6000.25, 'rejected': 123.5},
  ],
  'receipts': [
    for (var r = 0; r < 2; r++)
      {'id': 'g$r', 'no': 'GRN26-00${r + 1}', 'date': '2026-12-1$r', 'notes': 'Truck MH-12-AB-1234, bags checked one by one',
       'received_by_name': 'Kamlabai Shankarrao Deshmukh',
       'lines': [
         for (var i = 0; i < 3; i++)
           {'purchase_line_id': 'pl$i', 'item_name': 'Urea 46 % neem coated fertiliser in 45 kg bags $i', 'unit': 'kg',
            'qty_received': 3000.125, 'qty_rejected': 61.75, 'reason': 'Torn and wet bags at the bottom of the truck'},
       ],
       'review': {'id': 'vr$r', 'on_time': r == 0 ? 5 : 2, 'quality': 3, 'price': null, 'days_late': r * 7, 'reject_pct': 2.06,
         'note': 'Came after two calls to the depot', 'edited': r == 1, 'version': 1}},
  ],
};

class _Procure extends ProcurementRepository {
  _Procure() : super(Dio());
  @override
  Future<Map<String, dynamic>> get(String path) async => path.startsWith('/v1/rfqs/')
      ? _rfqRow()
      : path.startsWith('/v1/purchase-requests/')
      ? Map<String, dynamic>.of(_requestRow)
      : _poRow();
}

// M13-B4: trips, long names, an excursion and a gap
const _haulLong = 'Shree Swami Samarth Refrigerated Roadways and Cold Chain Logistics';
Map<String, dynamic> _tripRow() => {
  'id': 'tr1', 'code': 'TRP26-0042', 'status': 'en_route', 'farm_id': 'f1', 'transporter_id': 'pa1', 'transporter_name': _haulLong,
  'vehicle_no': 'MH12AB1234', 'driver_name': 'Dnyaneshwar Balasaheb Kulkarni', 'from_text': 'Cold room near the pack house, east block',
  'to_name': _supLong, 'to_text': 'Vashi APMC fruit market gate number 7, Navi Mumbai', 'planned_at': '2026-12-11T03:30:00Z',
  'departed_at': '2026-12-11T04:00:00Z', 'odo_start': 123456.5, 'fuel_l': 45.5, 'freight': 98765432.5, 'freight_by': 'farm',
  'temp_min': -18.5, 'temp_max': 8, 'temp_source': 'trip', 'cold_excursion': true, 'version': 3, 'load_count': 3,
  'readings': {'count': 1234, 'last': 9.5, 'min': -18.5, 'max': 12.25, 'first_ts': '2026-12-11T04:00:00Z', 'last_ts': '2026-12-11T09:00:00Z'},
  'meters': [{'id': 'm1', 'name': 'Cargo temperature', 'device_id': 'd1', 'device_name': 'Reefer logger on the long-haul truck'}],
  'excursions': [
    {'id': 'e1', 'started_at': '2026-12-11T05:00:00Z', 'ended_at': '2026-12-11T05:50:00Z', 'minutes': 50, 'peak': 12.25, 'ongoing': false},
    {'id': 'e2', 'started_at': '2026-12-11T08:00:00Z', 'ended_at': '2026-12-11T09:00:00Z', 'minutes': 60, 'peak': 9.5, 'ongoing': true},
  ],
  'gaps': [{'from': '2026-12-11T06:00:00Z', 'to': '2026-12-11T07:45:00Z', 'minutes': 105}],
  'loads': [
    for (var i = 0; i < 3; i++)
      {'id': 'tl$i', 'ref_type': 'sale_line', 'label': 'Sale EX-2026-0042 · LOT-2026-12-0$i Thompson seedless export grade',
       'qty': 12345.5, 'unit': 'kg', 'lot_id': 'l$i', 'lot_cold_excursion': i == 0, 'note': 'Top layer of the reefer, crates 1 to 40'},
  ],
};

class _Trips extends TripsRepository {
  _Trips() : super(Dio());
  @override
  Future<Map<String, dynamic>> get(String id) async => _tripRow();
  @override
  Future<List<Map<String, dynamic>>> options(String path, [Map<String, dynamic> query = const {}]) async => [
    for (var i = 0; i < 3; i++)
      {'id': 'o$i', 'name': '$_haulLong $i', 'code': 'LOT-2026-12-1$i', 'qty_left': 12345.5, 'unit': 'kg', 'crop_name': 'Grapes', 'version': 1},
  ];
  @override
  Future<Map<String, dynamic>> sale(String id) async => {
    'id': 's1', 'party_id': 'o1', 'party_name': '$_haulLong 1',
    'lines': [
      for (var i = 0; i < 3; i++) {'id': 'sl$i', 'lot_code': 'LOT-2026-12-0$i', 'qty': 12345.5, 'unit': 'kg', 'crop_name': 'Grapes'},
    ],
  };
}

// M13-B2: loans and finance records, long names and large amounts
const _lenderLong = 'Maharashtra State Co-operative Agriculture and Rural Development Bank';
Map<String, dynamic> _loanRow(String id) => {
  'id': id, 'lender_id': 'pl1', 'lender_name': _lenderLong, 'kind': 'equipment', 'principal': 98765432.5,
  'rate_pct': 11.75, 'method': 'emi', 'tenure_months': 84, 'moratorium_months': 6, 'start_on': '2026-01-15',
  'purpose': 'Tractor, rotavator and a drip system for the whole east block', 'status': 'active', 'disbursed': 50000000,
  'outstanding': 87654321.25, 'next_due_on': '2026-12-15', 'next_due_amount': 1876543.21, 'overdue_amount': 3753086.42,
  'payments': 3, 'version': 1,
  'installments': [
    for (var i = 1; i <= 14; i++)
      {'id': 'i$i', 'no': i, 'due_on': '2026-${((i - 1) % 12 + 1).toString().padLeft(2, '0')}-15',
       'principal': 1234567.89, 'interest': 654321.98, 'paid_principal': i < 3 ? 1234567.89 : (i == 3 ? 1000 : 0),
       'paid_interest': i < 4 ? 654321.98 : 0, 'paid_on': i < 3 ? '2026-02-15' : null, 'prepayment': i == 2,
       'status': i < 3 ? 'paid' : (i < 6 ? 'overdue' : 'due')},
  ],
};

class _Loans extends LoansRepository {
  _Loans() : super(Dio());
  @override
  Future<PageData<Json>> loans(ListQuery q, String? cursor) async => PageData([_loanRow('ln1'), _loanRow('ln2')]);
  @override
  Future<Json> loan(String id) async => _loanRow(id);
  @override
  Future<List<Json>> parties(List<String> kinds) async => [
    {'id': 'pl1', 'name': _lenderLong, 'kind': kinds.first},
  ];
  @override
  Future<Json> preview(Json terms) async => {
    'installments': [
      {'no': 1, 'due_on': '2026-02-15', 'principal': 0, 'interest': 967078.36},
      {'no': 2, 'due_on': '2026-03-15', 'principal': 1234567.89, 'interest': 967078.36},
    ],
    'total_interest': 45678901.23,
    'total': 144444333.73,
  };
  @override
  Future<List<Json>> payments(String lenderId, String loanId) async => [
    for (var i = 0; i < 3; i++)
      {'id': 'py$i', 'date': '2026-0${i + 2}-15', 'direction': i == 0 ? 'in' : 'out', 'amount': 98765432.5, 'status': 'posted',
       'allocations': [
         {'loan_id': loanId, 'amount': 98765432.5, 'principal': 87654321.25, 'interest': 11111111.25, 'prepay': i == 2},
       ]},
  ];
  @override
  Future<PageData<Json>> finance(ListQuery q, String? cursor) async => PageData([
    for (var i = 0; i < 4; i++)
      {'id': 'f$i', 'kind': 'insurance', 'title': 'Pradhan Mantri Fasal Bima Yojana kharif cover for soybean and cotton',
       'provider_id': 'pl1', 'provider_name': 'Agriculture Insurance Company of India Limited', 'ref_no': 'POL/2026/00012345',
       'amount': 25000000, 'premium': 500000, 'start_on': '2026-06-01', 'end_on': '2026-11-30', 'due_on': '2026-12-15',
       'status': 'claimed', 'notes': '', 'version': 1},
  ]);
}

Future<void> _pump(WidgetTester t, Size size, Widget page, {double scale = 1, String lang = 'en'}) async {
  t.view.physicalSize = size;
  t.view.devicePixelRatio = 1;
  addTearDown(t.view.reset);
  await t.pumpWidget(
    ProviderScope(
      overrides: [
        workRepositoryProvider.overrideWithValue(_Work()),
        farmRepositoryProvider.overrideWithValue(_Farm()),
        stockRepositoryProvider.overrideWithValue(_Stock()),
        procurementRepositoryProvider.overrideWithValue(_Procure()),
        tripsRepositoryProvider.overrideWithValue(_Trips()),
        moneyRepositoryProvider.overrideWithValue(_Money()),
        ledgerRepositoryProvider.overrideWithValue(_Ledger()),
        loansRepositoryProvider.overrideWithValue(_Loans()),
        harvestRepositoryProvider.overrideWithValue(_Harvest()),
        assetsRepositoryProvider.overrideWithValue(_Assets()),
        recordsRepositoryProvider.overrideWithValue(_Records()),
        attachmentsRepositoryProvider.overrideWithValue(_Attachments()),
        insightsRepositoryProvider.overrideWithValue(_Insights()),
        orgFormatProvider.overrideWith(_Format.new),
        orgAccessProvider.overrideWith(_Owner.new),
        entityApiProvider.overrideWithValue(_Entity()),
        // M13-B5 pages read through LocalCache (real file IO never finishes under the test's fake clock)
        nurseryBatchProvider.overrideWith((ref, id) async => _Entity()._answer('/v1/nursery-batches/$id')),
        incidentProvider.overrideWith((ref, id) async => _Entity()._answer('/v1/incidents/$id')),
        incidentDamageProvider.overrideWith((ref, id) async => _Entity()._answer('/v1/incident-impacts')),
        batchDamageProvider.overrideWith(
          (ref, id) async => [for (final x in _Entity()._answer('/v1/incident-impacts')['items'] as List) (x as Map).cast<String, dynamic>()],
        ),
        teamRepositoryProvider.overrideWithValue(_Team()),
        notifyPrefsProvider.overrideWith(_Prefs.new),
        alertSettingsProvider.overrideWith(_AlertSettings.new),
        pushControllerProvider.overrideWith(_NoPush.new),
        dioProvider.overrideWithValue(_fakeDio()),
        authControllerProvider.overrideWith(_SignedInOwner.new),
        areaUnitsProvider.overrideWith((_) async => const [
          AreaUnit.acre,
          AreaUnit('guntha', {'en': 'Guntha', 'hi': 'गुंठा'}, 101.17141056),
        ]),
      ],
      child: MaterialApp(
        locale: Locale(lang),
        localizationsDelegates: const [
          AppLocalizations.delegate,
          FormBuilderLocalizations.delegate,
          GlobalMaterialLocalizations.delegate,
          GlobalWidgetsLocalizations.delegate,
          GlobalCupertinoLocalizations.delegate,
        ],
        supportedLocales: AppLocalizations.supportedLocales,
        builder: (c, child) => MediaQuery(
          data: MediaQuery.of(c).copyWith(textScaler: TextScaler.linear(scale)),
          child: child!,
        ),
        home: page,
      ),
    ),
  );
  await t.pumpAndSettle();
}



void main() {
  setUpAll(() async {
    dotenv.loadFromString(envString: 'APP_NAME=AcreNoble\nAPI_BASE_URL=http://localhost:8080');
    await LocalCache.initAt(Directory.systemTemp.createTempSync('resp').path);
  });
  final pages = <String, Widget Function()>{
    'Today': () => const TodayPage(),
    'Work': () => const WorkPage(),
    'Stock': () => const StockPage(),
    'Approvals': () => const ApprovalsPage(),
    'Money': () => const MoneyPage(),
    'Attendance': () => const MoneyPage(),
    'Expenses': () => const MoneyPage(),
    'Worker': () => const WorkerPage(personId: 'w1'),
    'Record': () => const RecordForm(table: 'activities'),
    'Sign in': () => const SignInPage(),
    'Farms': () => const FarmsPage(),
    'Farm map': () => const FarmMapPage(farmId: 'f1'),
    'Farm map: edit layout': () => const FarmMapPage(farmId: 'f1'),
    'Plot grid': () => const PlotGridPage(plotId: 'p1', title: 'North orchard › F1 › P1'),
    'Change password': () => const ChangePasswordPage(),
    'Harvest lots': () => const HarvestPage(),
    'Lot scan (typed code)': () => const LotScanPage(camera: false),
    'Sales': () => const HarvestPage(),
    'Lot trace': () => const LotTracePage(lotId: 'l1', code: 'L261206-001-12'),
    'Record harvest dialog': () => const HarvestPage(),
    'New sale dialog': () => const HarvestPage(),
    'Machines': () => const AssetsPage(),
    'Meters': () => const AssetsPage(),
    'Weather': () => const AssetsPage(),
    'Add machine dialog': () => const AssetsPage(),
    'Machine actions + breakdown dialog': () => const AssetsPage(),
    'Log hours dialog': () => const AssetsPage(),
    'Add reading dialog': () => const AssetsPage(),
    'Add weather dialog': () => const AssetsPage(),
    'Sensors': () => const AssetsPage(),
    'Add sensor dialog + token': () => const AssetsPage(),
    'Pump controls + start dialogs': () => const AssetsPage(),
    'Records: away': () => const RecordsPage(),
    'Records: documents': () => const RecordsPage(),
    'Records: incidents': () => const RecordsPage(),
    'Mark away dialog': () => const RecordsPage(),
    'Report incident dialog': () => const RecordsPage(),
    'Record waste dialog': () => const RecordsPage(),
    'Insights': () => const InsightsPage(),
    'Alerts': () => const InsightsPage(),
    'Search': () => const InsightsPage(),
    'Team: members': () => const TeamPage(),
    'Team: roles': () => const TeamPage(),
    'Add member dialog + password': () => const TeamPage(),
    'Member sheet': () => const TeamPage(),
    'Role editor': () => const RolePage(roleId: 'r1'),
    'Worker edit dialog': () => const WorkerPage(personId: 'w1'),
    'Pay wages dialogs': () => const WorkerPage(personId: 'w1'),
    'Farm settings dialog': () => const _SettingsHost(),
    'Notifications': () => const NotificationsPage(),
    'Alerts & costs': () => const AlertSettingsPage(),
    'Record: add worker dialog': () => const RecordForm(table: 'activities'),
    // M10c-B5
    'Stock: parties + party form': () => const StockPage(),
    'Item + move stock dialog': () => const ItemPage(itemId: 'i1'),
    'Purchase form': () => const PurchaseFormPage(purchaseId: 'p1'),
    'Approval rules + rule dialog': () => const ApprovalRulesPage(),
    'Money: payments': () => const MoneyPage(),
    'Money: budgets + budget dialog': () => const MoneyPage(),
    'Money: dues': () => const MoneyPage(),
    'Payment form': () => const PaymentFormPage(paymentId: 'pay1'),
    'Sale form': () => const SaleFormPage(),
    'Sale + return dialog': () => const SalePage(saleId: 's1'),
    'Lot actions: merge dialog': () => const LotTracePage(lotId: 'l1', code: 'L261206-001-12'),
    'Lot label with QR': () => const LotTracePage(lotId: 'l1', code: 'L261206-001-12'),
    // M10c-B6
    'Work: board': () => const WorkPage(),
    'Work: calendar': () => const WorkPage(),
    'Work: schedules': () => const WorkPage(),
    'Task page': () => const TaskPage(taskId: 'a1'),
    'Observation page': () => const ObservationPage(observationId: 'o1'),
    'Batch page + stage dialog': () => const BatchPage(batchId: 'b1'),
    'Batch form': () => const BatchForm(),
    // M13-B5: nursery batches and weather damage
    'Work: nursery': () => const WorkPage(),
    'Nursery page': () => const NurseryPage(batchId: 'nb1'),
    'Incident page': () => const IncidentPage(incidentId: 'in1'),
    // M13-B8: the record forms behind the nursery and damage sheets
    'Nursery page: transplant form': () => const NurseryPage(batchId: 'nb1'),
    'Incident page: impact form': () => const IncidentPage(incidentId: 'in1'),
    // M13-B6: electricity bills, solar card (Asset page), market prices, sale hint (Sale form)
    'Assets: bills + bill form': () => const AssetsPage(),
    'Stock: market prices + price form': () => const StockPage(),
    'Market price import dialog': () => const StockPage(),
    // M13-B7: visitor register (gate)
    'Gate: on site + check-in form': () => const GatePage(),
    'Gate: all visits + visit edit': () => const GatePage(),
    'Schedule form': () => const ScheduleForm(),
    'Plant page': () => const PlantPage(plantId: 'pl1', code: 'NO-B1-F1-P1-R02-004'),
    'Plot grid: select by variety': () => const PlotGridPage(plotId: 'p1', title: 'North orchard › F1 › P1'),
    // M10c-B7
    'B7 tab: certifications': () => const RecordsPage(),
    'B7 tab: inspections': () => const RecordsPage(),
    'B7 tab: risks': () => const RecordsPage(),
    'B7 tab: cover plans': () => const RecordsPage(),
    'B7 tab: breakdowns': () => const AssetsPage(),
    'B7 tab: water': () => const AssetsPage(),
    'B7 tab: lab tests': () => const AssetsPage(),
    'B7 tab: months': () => const InsightsPage(),
    'Inspection page': () => InspectionPage(id: '${_b7Inspection['id']}', row: ApiRow(_b7Inspection), onChanged: () {}),
    'Asset page': () => const AssetPage(assetId: 'a1'),
    'Meter page': () => const MeterPage(meterId: 'm1'),
    'Device page (controller)': () => const DevicePage(deviceId: 'd1'),
    'Ingest keys': () => const IngestKeysPage(),
    'Record form (all field kinds)': () => const rf.RecordForm(title: _long, fields: _b7Fields, initial: _b7Initial, canDelete: true),
    // M10c-B8
    'Ask your farm': () => const AskPage(),
    'Vendor clouds': () => const VendorConnectionsPage(),
    // M10c-B10
    'Recall (lot)': () => const RecallPage(lotId: 'l1', code: 'L261206-001-12'),
    'Recall (product)': () => const RecallPage(),
    // M12-B1 livestock
    'Animals tab': () => const LivestockPage(),
    'Animals tab: groups': () => const LivestockPage(),
    'Animal page': () => const AnimalPage(animalId: 'an1'),
    'Group page: animals + selection': () => const GroupPage(groupId: 'g1'),
    'Group page: add several': () => const GroupPage(groupId: 'g1'),
    'Group page: history': () => const GroupPage(groupId: 'g1'),
    // M12-B2 health & breeding
    'Animals tab: due': () => const LivestockPage(),
    'Animal page: health form': () => const AnimalPage(animalId: 'an1'),
    'Animal page: breeding + birth form': () => const AnimalPage(animalId: 'an1'),
    // M12-B3 production
    'Production session': () => const ProductionSessionPage(groupId: 'g1'),
    'Group page: production': () => const GroupPage(groupId: 'g1'),
    // M12-B4 feed, fodder & grazing
    'Group page: feed': () => const GroupPage(groupId: 'g1'),
    'Group page: give feed form': () => const GroupPage(groupId: 'g1'),
    'Animals tab: pastures': () => const LivestockPage(),
    // M12-B6: every livestock form and dialog
    for (final f in _livestockForms.entries) f.key: f.value.page,
    'Withdrawal reason dialog': () => const _DialogHost(),
    // M13-B1: books — every tab, report, dialog and the account ledger
    'Books: trial balance': () => const BooksPage(),
    'Books: profit and loss': () => const BooksPage(),
    'Books: balance sheet': () => const BooksPage(),
    'Books: cash book': () => const BooksPage(),
    'Books: journal': () => const BooksPage(),
    'Books: journal entry': () => const BooksPage(),
    'Books: new journal': () => const BooksPage(),
    'Books: accounts': () => const BooksPage(),
    'Books: account dialog': () => const BooksPage(),
    'Books: periods': () => const BooksPage(),
    'Books: add period': () => const BooksPage(),
    'Account ledger': () => const AccountLedgerPage(accountId: 'a2', name: '1400 $_acctLong'),
    // M13-B2: loans and finance records — lists, the loan page and every form
    'Loans: list': () => const LoansPage(),
    'Loans: loan form': () => const LoansPage(),
    'Loans: new lender': () => const LoansPage(),
    'Loans: finance': () => const LoansPage(),
    'Loans: finance form': () => const LoansPage(),
    'Loans: loan page': () => const LoanPage(loanId: 'ln1'),
    'Loans: repay': () => const LoanPage(loanId: 'ln1'),
    'Loans: receive': () => const LoanPage(loanId: 'ln1'),
    // M13-B3: procurement — the two Stock tabs, both forms, the RFQ page with its dialogs, the PO page with its dialogs
    'Procure: requests': () => const StockPage(),
    'Procure: RFQs': () => const StockPage(),
    'Procure: request form': () => const RequestFormPage(requestId: 'pr1'),
    'Procure: RFQ form': () => const RFQFormPage(rfqId: 'rf1'),
    'Procure: RFQ page': () => const RFQPage(rfqId: 'rf1'),
    'Procure: quote form': () => const RFQPage(rfqId: 'rf1'),
    'Procure: award dialog': () => const RFQPage(rfqId: 'rf1'),
    'Procure: PO page': () => const PurchasePage(purchaseId: 'p2'),
    'Procure: goods receipt': () => const PurchasePage(purchaseId: 'p2'),
    'Procure: review dialog': () => const PurchasePage(purchaseId: 'p2'),
    // M13-B4: trips — the Stock tab, the form from a sale, the trip page and its dialogs
    'Trips: list': () => const StockPage(),
    'Trips: form': () => const TripFormPage(saleId: 's1'),
    'Trips: trip page': () => const TripPage(tripId: 'tr1'),
    'Trips: deliver dialog': () => const TripPage(tripId: 'tr1'),
    'Trips: reading dialog': () => const TripPage(tripId: 'tr1'),
    'Trips: add lot': () => const TripPage(tripId: 'tr1'),
    'Trips: attach logger': () => const TripPage(tripId: 'tr1'),
    // M10c-B9: the last two pages outside the matrix
    'Settings': () => const SettingsPage(),
    'Files': () => const MediaPage(),
  };
  for (final s in _sizes.entries) {
    for (final p in pages.entries) {
      for (final (scale, lang) in [(1.0, 'en'), (1.5, 'en'), (1.3, 'hi')]) {
        testWidgets('${p.key} · ${s.key} · text ×$scale · $lang', (t) async {
          await _pump(t, s.value, p.value(), scale: scale, lang: lang);
          if (p.key.startsWith('Books')) await _books(t, p.key.substring(7));
          if (p.key.startsWith('Loans')) await _loans(t, p.key.substring(7));
          if (p.key.startsWith('Procure')) await _procure(t, p.key.substring(9));
          if (p.key.startsWith('Trips')) await _trips(t, p.key.substring(7));
          if (p.key == 'Record') {
            // choose Spray: product, dose and PPE appear
            await t.tap(find.byKey(const Key('record-type')));
            await t.pumpAndSettle();
            await t.tap(find.text(lang == 'hi' ? 'छिड़काव' : 'Spray').last);
            await t.pumpAndSettle();
            expect(find.byKey(const Key('record-product')), findsOneWidget);
            await t.ensureVisible(find.byKey(const Key('record-product')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('record-product')).hitTestable(), findsOneWidget, reason: 'product reachable');
            await t.tap(find.byKey(const Key('record-product')));
            await t.pumpAndSettle();
            await t.tap(find.textContaining('Imidacloprid').last);
            await t.pumpAndSettle();
            await t.scrollUntilVisible(
              find.byKey(const Key('record-ppe')),
              100,
              scrollable: find.descendant(of: find.byType(ListView), matching: find.byType(Scrollable)).first,
            );
            expect(find.byKey(const Key('record-save')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Alerts & costs') {
            await t.scrollUntilVisible(
              find.byKey(const Key('settings-save')),
              200,
              scrollable: find.descendant(of: find.byType(ListView), matching: find.byType(Scrollable)).first,
            );
            await t.pumpAndSettle();
            expect(find.byKey(const Key('settings-save')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Record: add worker dialog') {
            await t.scrollUntilVisible(
              find.byKey(const Key('record-add-labour')),
              100,
              scrollable: find.descendant(of: find.byType(ListView), matching: find.byType(Scrollable)).first,
            );
            await t.pumpAndSettle();
            await t.tap(find.byKey(const Key('record-add-labour')));
            await t.pumpAndSettle();
            await t.ensureVisible(find.byKey(const Key('line-ok')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('line-ok')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Notifications') {
            expect(find.byKey(const Key('push-status')), findsOneWidget);
            for (final k in ['notify-alerts', 'notify-digest', 'notify-tasks']) {
              await t.scrollUntilVisible(
                find.byKey(Key(k)),
                100,
                scrollable: find.descendant(of: find.byType(ListView), matching: find.byType(Scrollable)).first,
              );
              await t.ensureVisible(find.byKey(Key(k)));
              await t.pumpAndSettle();
              expect(find.byKey(Key(k)).hitTestable(), findsOneWidget, reason: k);
            }
          }
          if (p.key == 'Team: roles') {
            await t.ensureVisible(find.byType(Tab).at(1));
            await t.pumpAndSettle();
            await t.tap(find.byType(Tab).at(1));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('team-add-role')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Add member dialog + password') {
            await t.tap(find.byKey(const Key('team-add-member')));
            await t.pumpAndSettle();
            await t.enterText(find.byKey(const Key('member-name')), 'Rameshwar Prasad Vishwakarma');
            await t.enterText(find.byKey(const Key('member-login')), 'rameshwar');
            await t.ensureVisible(find.byKey(const Key('member-role')));
            await t.pumpAndSettle();
            await t.tap(find.byKey(const Key('member-role')));
            await t.pumpAndSettle();
            await t.tap(find.text(_longRole).last);
            await t.pumpAndSettle();
            await t.ensureVisible(find.byKey(const Key('member-age')));
            await t.tap(find.byKey(const Key('member-age')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('member-save')).hitTestable(), findsOneWidget);
            await t.tap(find.byKey(const Key('member-save')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('member-done')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Member sheet') {
            await t.scrollUntilVisible(
              find.byKey(const Key('member-Ravi')),
              100,
              scrollable: find.descendant(of: find.byType(CustomScrollView), matching: find.byType(Scrollable)).first,
            );
            await t.pumpAndSettle();
            await t.tap(find.byKey(const Key('member-Ravi')));
            await t.pumpAndSettle();
            await t.ensureVisible(find.byKey(const Key('member-sheet-remove')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('member-sheet-remove')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Role editor') {
            final list = find.descendant(of: find.byType(ListView), matching: find.byType(Scrollable)).first;
            await t.scrollUntilVisible(find.byKey(const Key('role-group-work')), 100, scrollable: list);
            await t.pumpAndSettle();
            await t.tap(find.byKey(const Key('role-group-work')));
            await t.pumpAndSettle();
            await t.scrollUntilVisible(find.byKey(const Key('role-save')), 100, scrollable: list);
            await t.pumpAndSettle();
            expect(find.byKey(const Key('role-save')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Worker edit dialog') {
            await t.tap(find.byKey(const Key('worker-edit')));
            await t.pumpAndSettle();
            await t.ensureVisible(find.byKey(const Key('worker-save')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('worker-save')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Pay wages dialogs') {
            await t.ensureVisible(find.byKey(const Key('ledger-pay-wages')));
            await t.tap(find.byKey(const Key('ledger-pay-wages')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('wages-next')).hitTestable(), findsOneWidget);
            await t.tap(find.byKey(const Key('wages-calc')));
            await t.tap(find.byKey(const Key('wages-next')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('money-save')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Farm settings dialog') {
            await t.tap(find.byKey(const Key('open-settings')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('settings-area-unit')), findsOneWidget);
            await t.ensureVisible(find.byKey(const Key('settings-save')));
            expect(find.byKey(const Key('settings-save')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Attendance' || p.key == 'Expenses') {
            await t.ensureVisible(find.byType(Tab).at(p.key == 'Attendance' ? 1 : 2)); // the tab bar scrolls on small phones
            await t.pumpAndSettle();
            await t.ensureVisible(find.byType(Tab).at(p.key == 'Attendance' ? 1 : 2));
            await t.pumpAndSettle();
            await t.tap(find.byType(Tab).at(p.key == 'Attendance' ? 1 : 2));
            await t.pumpAndSettle();
          }
          if (p.key == 'Sales') {
            await t.ensureVisible(find.byType(Tab).at(1));
            await t.pumpAndSettle();
            await t.tap(find.byType(Tab).at(1));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('harvest-new-sale')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Machines') {
            expect(find.byKey(const Key('assets-add')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Meters' || p.key == 'Weather') {
            await t.ensureVisible(find.byType(Tab).at(p.key == 'Meters' ? 1 : 2));
            await t.pumpAndSettle();
            await t.tap(find.byType(Tab).at(p.key == 'Meters' ? 1 : 2));
            await t.pumpAndSettle();
            if (p.key == 'Weather') expect(find.byKey(const Key('weather-add')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Machine actions + breakdown dialog' || p.key == 'Log hours dialog') {
            await t.tap(find.byKey(const Key('asset-Mahindra Arjun Novo 605 DI-i with front loader')));
            await t.pumpAndSettle();
            final breakdown = p.key != 'Log hours dialog';
            final action = Key(breakdown ? 'asset-breakdown' : 'asset-log-hours');
            expect(find.byKey(action).hitTestable(), findsOneWidget);
            await t.tap(find.byKey(action));
            await t.pumpAndSettle();
            final k = breakdown ? 'breakdown-desc' : 'asset-hours-value';
            await t.ensureVisible(find.byKey(Key(k)));
            await t.pumpAndSettle();
            expect(find.byKey(Key(k)).hitTestable(), findsOneWidget);
            final save = find.widgetWithText(FilledButton, lang == 'hi' ? 'सहेजें' : 'Save');
            expect(save.hitTestable(), findsOneWidget);
          }
          if (p.key == 'Sensors' || p.key == 'Add sensor dialog + token') {
            await t.ensureVisible(find.byType(Tab).at(3));
            await t.pumpAndSettle();
            await t.tap(find.byType(Tab).at(3));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('sensor-add')).hitTestable(), findsOneWidget);
            if (p.key == 'Sensors') {
              await t.tap(find.byKey(const Key('sensor-$_long soil probe')));
              await t.pumpAndSettle();
              expect(find.textContaining('70b3d57ed0000001'), findsOneWidget, reason: 'sheet open');
              await t.scrollUntilVisible(
                find.byKey(const Key('sensor-metric-moisture_15')),
                80,
                scrollable: find.descendant(of: find.byType(BottomSheet), matching: find.byType(Scrollable)).first,
              );
              await t.pumpAndSettle();
              expect(find.byKey(const Key('sensor-metric-moisture_15')).hitTestable(), findsOneWidget);
            } else {
              await t.tap(find.byKey(const Key('sensor-add')));
              await t.pumpAndSettle();
              for (final k in ['sensor-model', 'sensor-ext', 'sensor-name', 'sensor-save']) {
                await t.ensureVisible(find.byKey(Key(k)));
                await t.pumpAndSettle();
                expect(find.byKey(Key(k)).hitTestable(), findsOneWidget, reason: k);
              }
              await t.enterText(find.byKey(const Key('sensor-ext')), '70b3d57ed0000002');
              await t.enterText(find.byKey(const Key('sensor-name')), 'Drip line 1');
              await t.tap(find.byKey(const Key('sensor-save')));
              await t.pumpAndSettle();
              for (final k in ['sensor-token', 'sensor-token-done']) {
                await t.ensureVisible(find.byKey(Key(k)));
                await t.pumpAndSettle();
                expect(find.byKey(Key(k)).hitTestable(), findsOneWidget, reason: k);
              }
            }
          }
          if (p.key == 'Pump controls + start dialogs') {
            await t.ensureVisible(find.byType(Tab).at(3));
            await t.pumpAndSettle();
            await t.tap(find.byType(Tab).at(3));
            await t.pumpAndSettle();
            await t.scrollUntilVisible(
              find.byKey(const Key('sensor-Borewell pump')),
              80,
              scrollable: find
                  .descendant(of: find.byWidgetPredicate((w) => w is PagedListView), matching: find.byType(Scrollable))
                  .first,
            );
            await t.pumpAndSettle();
            await t.tap(find.byKey(const Key('sensor-Borewell pump')));
            await t.pumpAndSettle();
            final sheet = find.descendant(of: find.byType(BottomSheet), matching: find.byType(Scrollable)).first;
            for (final k in ['command-stop', 'command-start']) {
              await t.scrollUntilVisible(find.byKey(Key(k)), 80, scrollable: sheet);
              await t.pumpAndSettle();
              expect(find.byKey(Key(k)).hitTestable(), findsOneWidget, reason: k);
            }
            await t.tap(find.byKey(const Key('command-start')));
            await t.pumpAndSettle();
            for (final k in ['command-minutes', 'command-next']) {
              await t.ensureVisible(find.byKey(Key(k)));
              await t.pumpAndSettle();
              expect(find.byKey(Key(k)).hitTestable(), findsOneWidget, reason: k);
            }
            await t.tap(find.byKey(const Key('command-next')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('command-confirm')).hitTestable(), findsOneWidget);
            await t.tap(find.byKey(const Key('command-confirm')));
            await t.pumpAndSettle();
          }
          if (p.key == 'Add reading dialog' || p.key == 'Add weather dialog') {
            final reading = p.key == 'Add reading dialog';
            await t.ensureVisible(find.byType(Tab).at(reading ? 1 : 2));
            await t.pumpAndSettle();
            await t.tap(find.byType(Tab).at(reading ? 1 : 2));
            await t.pumpAndSettle();
            await t.tap(find.byKey(reading ? const Key('meter-reading-$_long pump electricity meter') : const Key('weather-add')));
            await t.pumpAndSettle();
            final keys = reading ? ['reading-value', 'assets-save'] : ['weather-rain', 'weather-tmin', 'weather-tmax', 'weather-save'];
            for (final k in keys) {
              await t.ensureVisible(find.byKey(Key(k)));
              await t.pumpAndSettle();
              expect(find.byKey(Key(k)).hitTestable(), findsOneWidget, reason: k);
            }
          }
          if (p.key.startsWith('Records') || p.key.endsWith('incident dialog') || p.key == 'Record waste dialog' || p.key == 'Mark away dialog') {
            final tab = switch (p.key) {
              'Records: documents' => 2,
              'Records: incidents' || 'Report incident dialog' => 3,
              'Record waste dialog' => 4,
              _ => 0,
            };
            if (tab > 0) {
              await t.ensureVisible(find.byType(Tab).at(tab));
              await t.pumpAndSettle();
              await t.ensureVisible(find.byType(Tab).at(tab));
              await t.pumpAndSettle();
              await t.tap(find.byType(Tab).at(tab));
              await t.pumpAndSettle();
            }
            final fab = switch (tab) { 0 => 'records-away', 3 => 'records-incident', 4 => 'records-waste', _ => '' };
            if (fab.isNotEmpty) expect(find.byKey(Key(fab)).hitTestable(), findsOneWidget, reason: fab);
            final keys = switch (p.key) {
              'Mark away dialog' => ['away-person', 'away-dates', 'away-save'],
              'Report incident dialog' => ['incident-kind', 'incident-severity', 'incident-desc', 'incident-save'],
              'Record waste dialog' => ['waste-stream', 'waste-qty', 'waste-unit', 'waste-method', 'waste-save'],
              _ => <String>[],
            };
            if (keys.isNotEmpty) {
              await t.tap(find.byKey(Key(fab)));
              await t.pumpAndSettle();
              for (final k in keys) {
                await t.ensureVisible(find.byKey(Key(k)));
                await t.pumpAndSettle();
                expect(find.byKey(Key(k)).hitTestable(), findsOneWidget, reason: k);
              }
            }
          }
          if (p.key == 'Farm map: edit layout') {
            await t.tap(find.byKey(const Key('edit-layout')));
            await t.pumpAndSettle();
            for (final k in ['edit-layout', 'layout-save']) {
              expect(find.byKey(Key(k)).hitTestable(), findsOneWidget, reason: k);
            }
          }
          if (p.key == 'Add machine dialog') {
            await t.tap(find.byKey(const Key('assets-add')));
            await t.pumpAndSettle();
            for (final k in ['asset-name', 'asset-type', 'asset-hours', 'assets-save']) {
              await t.ensureVisible(find.byKey(Key(k)));
              await t.pumpAndSettle();
              expect(find.byKey(Key(k)).hitTestable(), findsOneWidget, reason: k);
            }
          }
          if (p.key == 'Harvest lots') {
            expect(find.byKey(const Key('harvest-record')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Record harvest dialog' || p.key == 'New sale dialog') {
            final sale = p.key == 'New sale dialog';
            if (sale) {
              await t.ensureVisible(find.byType(Tab).at(1));
              await t.pumpAndSettle();
              await t.tap(find.byType(Tab).at(1));
              await t.pumpAndSettle();
            }
            await t.tap(find.byKey(Key(sale ? 'harvest-new-sale' : 'harvest-record')));
            await t.pumpAndSettle();
            for (final k in sale ? ['sale-buyer', 'sale-lot', 'sale-qty', 'sale-price'] : ['lot-place', 'lot-qty', 'lot-grade']) {
              await t.ensureVisible(find.byKey(Key(k)));
              await t.pumpAndSettle();
              expect(find.byKey(Key(k)).hitTestable(), findsOneWidget, reason: k);
            }
            expect(find.byKey(Key(sale ? 'sale-save' : 'lot-save')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Lot trace') {
            await t.scrollUntilVisible(
              find.byKey(const Key('trace-chem-c1')),
              100,
              scrollable: find.descendant(of: find.byKey(const Key('trace-list')), matching: find.byType(Scrollable)).first,
            );
            expect(find.byKey(const Key('trace-chem-c1')), findsOneWidget);
          }
          if (p.key == 'Attendance') {
            expect(find.byKey(const Key('att-save')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Worker') {
            expect(find.byKey(const Key('ledger-give')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Today') {
            await t.drag(find.byType(ListView).first, const Offset(0, -300));
            await t.pumpAndSettle();
            await t.dragUntilVisible(find.byKey(const Key('done-a1')), find.byType(ListView).first, const Offset(0, 40));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('done-a1')).hitTestable(), findsOneWidget, reason: 'Mark done must not sit under the + Record button');
          }
          if (p.key == 'Insights') {
            expect(find.byKey(const Key('insights-recompute')).hitTestable(), findsOneWidget);
            expect(find.textContaining('not entered'), findsOneWidget);
          }
          if (p.key == 'Alerts') {
            await t.ensureVisible(find.byType(Tab).at(2));
            await t.pumpAndSettle();
            await t.tap(find.byType(Tab).at(2));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('alert-menu-budget')).hitTestable(), findsOneWidget);
            await t.tap(find.byKey(const Key('alert-menu-budget')));
            await t.pumpAndSettle();
            expect(find.text(lang == 'hi' ? 'हल हुआ' : 'Resolve').hitTestable(), findsOneWidget);
          }
          Future<void> build(String k) async {
            final f = find.byKey(Key(k));
            if (f.evaluate().isEmpty) {
              // lazily built list item: scroll the page's list until it exists
              const lists = {
                'Purchase form': 'purchase-form',
                'Payment form': 'payment-form',
                'Sale form': 'sale-form',
                'Sale + return dialog': 'sale-detail',
                'Task page': 'task-form',
                'Observation page': 'observation-form',
                'Batch form': 'batch-form',
                'Batch page + stage dialog': 'batch-detail',
                'Nursery page': 'nursery-detail',
                'Incident page': 'incident-detail',
                'Nursery page: transplant form': 'nursery-detail',
                'Incident page: impact form': 'incident-detail',
                'Gate: on site + check-in form': 'gate-on-site',
                'Gate: all visits + visit edit': 'gate-all',
                'Schedule form': 'schedule-form',
                'Plant page': 'plant-list',
                'Animal page: health form': 'animal-list',
                'Animal page: breeding + birth form': 'animal-list',
                'Animal page: move form': 'animal-list',
                'Animal page: exit form': 'animal-list',
                'Animal page: sensor dialog': 'animal-list',
              };
              final list = find.descendant(of: find.byKey(Key(lists[p.key] ?? '')), matching: find.byType(Scrollable)).first;
              try {
                await t.scrollUntilVisible(f, 120, scrollable: list, maxScrolls: 30);
              } on StateError {
                await t.scrollUntilVisible(f, -120, scrollable: list, maxScrolls: 60);
              }


              await t.pumpAndSettle();
            }
          }
          Future<void> tapKey(String k) async {
            await build(k);
            await t.ensureVisible(find.byKey(Key(k)));
            await t.pumpAndSettle();
            await t.tap(find.byKey(Key(k)));
            await t.pumpAndSettle();
          }
          Future<void> reach(String k) async {
            await build(k);
            await t.ensureVisible(find.byKey(Key(k)));

            await t.pumpAndSettle();
            expect(find.byKey(Key(k)).hitTestable(), findsOneWidget, reason: k);
          }
          // a field of the open record form (its ListView builds fields lazily)
          Future<void> reachInForm(String k) async {
            final f = find.byKey(Key(k));
            if (f.evaluate().isEmpty) {
              final list = find.descendant(of: find.byType(rf.RecordForm), matching: find.byType(Scrollable)).first;
              await t.scrollUntilVisible(f, 120, scrollable: list, maxScrolls: 40);
            }
            await t.ensureVisible(f);
            await t.pumpAndSettle();
            expect(f.hitTestable(), findsOneWidget, reason: k);
          }
          Future<void> tab(int i) async {
            await t.ensureVisible(find.byType(Tab).at(i));
            await t.pumpAndSettle();
            await t.ensureVisible(find.byType(Tab).at(i));
            await t.pumpAndSettle();
            await t.tap(find.byType(Tab).at(i));
            await t.pumpAndSettle();
          }
          switch (p.key) {
            case 'Work: board':
              await tapKey('task-view');
              await t.tap(find.byIcon(Icons.view_kanban_outlined));
              await t.pumpAndSettle();
              expect(find.byKey(const Key('board-todo')), findsOneWidget);
              await reach('board-move-w1');
            case 'Work: calendar':
              await t.tap(find.byIcon(Icons.calendar_month_outlined));
              await t.pumpAndSettle();
              await reach('calendar-next');
            case 'Work: schedules':
              await tab(3);
              await reach('work-new-schedule');
            case 'Task page':
              for (final k in ['task-title', 'task-status', 'task-save', 'line-labour-lb1', 'photo-add']) {
                await reach(k);
              }
            case 'Observation page':
              for (final k in ['observation-severity', 'observation-open', 'observation-save', 'photo-add']) {
                await reach(k);
              }
            case 'Batch page + stage dialog':
              await reach('batch-damage');
              await reach('damage-crop_batch-f2');
              await reach('stage-st1');
              await tapKey('batch-log-stage');
              await reach('stage-stage');
              await reach('stage-save');
            case 'Work: nursery':
              await tab(4);
              await reach('nursery-NUR26-0042');
              await reach('work-new-nursery');
            case 'Nursery page':
              for (final k in ['nursery-stat-alive', 'nursery-unit-cost', 'nursery-log-transplanted-nl3', 'nursery-undo-nl3', 'nursery-record']) {
                await reach(k);
              }
              await tapKey('nursery-record');
              await reach('nursery-kind-stage');
            case 'Incident page':
              for (final k in ['damage-day-2026-12-08', 'damage-claim-fr1', 'damage-field-f1', 'damage-remove-im1', 'damage-add']) {
                await reach(k);
              }
              await tapKey('damage-add');
              await reach('damage-target-feature');
            case 'Nursery page: transplant form':
              await tapKey('nursery-record');
              await tapKey('nursery-kind-transplanted');
              for (final k in ['nlog-date', 'nlog-qty', 'nlog-crop_batch_id', 'nlog-notes', 'nlog-save']) {
                await reachInForm(k);
              }
            case 'Incident page: impact form':
              await tapKey('damage-add');
              await tapKey('damage-target-field');
              for (final k in ['damage-target_id', 'damage-area_pct', 'damage-qty_lost', 'damage-unit', 'damage-notes', 'damage-save']) {
                await reachInForm(k);
              }
            case 'Batch form':
              for (final k in ['batch-farm', 'batch-crop', 'batch-season', 'batch-save']) {
                await reach(k);
              }
            case 'Schedule form':
              for (final k in ['schedule-title', 'schedule-freq-weekly', 'schedule-day-1', 'schedule-active', 'schedule-save']) {
                await reach(k);
              }
            case 'Plant page':
              expect(find.byKey(const Key('plant-seasons')), findsOneWidget);
              await reach('plant-event-e4');
            case 'Plot grid: select by variety':
              await tapKey('grid-colour-by');
              await t.tap(find.text(lang == 'hi' ? 'रंग: इस साल उपज' : 'Colour: yield this year').last);
              await t.pumpAndSettle();
              await t.tap(find.byIcon(Icons.filter_alt_outlined));
              await t.pumpAndSettle();
              await tapKey('grid-select-variety');
              expect(find.byKey(const Key('grid-variety-0')), findsOneWidget);
            case 'Asset page':
              await reach('solar-title');
            case 'Assets: bills + bill form':
              await tab(t.widgetList(find.byType(Tab)).length - 1);
              await reach('bill-2026-11-01');
              await tapKey('bill-add');
              for (final k in ['bill-meter', 'bill-provider', 'bill-from', 'bill-units', 'bill-export-credit', 'bill-total', 'bill-save']) {
                await reach(k);
              }
            case 'Gate: on site + check-in form':
              await reach('visit-$_long');
              await reach('check-out-$_long');
              await tapKey('gate-check-in');
              for (final k in ['visit-name', 'visit-purpose', 'visit-farm_id', 'visit-phone', 'visit-vehicle_no', 'visit-chk_safety_briefing',
                'visit-ack', 'visit-save']) {
                await reachInForm(k);
              }
            case 'Gate: all visits + visit edit':
              await tab(1);
              await reach('visit-Asha');
              await tapKey('visit-Asha');
              for (final k in ['visit-material_out', 'visit-save']) {
                await reachInForm(k);
              }
            case 'Stock: market prices + price form':
              await tab(t.widgetList(find.byType(Tab)).length - 1);
              await reach('price-Mango Alphonso (Hapus)-Agricultural Produce Market Committee, Vashi');
              await tapKey('price-add');
              for (final k in ['price-crop', 'price-market', 'price-date', 'price-modal', 'price-max', 'price-unit', 'price-save']) {
                await reach(k);
              }
            case 'Market price import dialog':
              await tab(t.widgetList(find.byType(Tab)).length - 1);
              await tapKey('price-import');
              await reach('price-csv');
              await reach('price-import-go');
            case 'Stock: parties + party form':
              await tab(5);
              await tapKey('stock-add-party');
              await reach('party-name');
              await reach('party-save');
            case 'Item + move stock dialog':
              await tapKey('item-move');
              await tapKey('move-kind');
              await t.tap(find.text(lang == 'hi' ? 'दूसरे भंडार में भेजें' : 'Move to another store').last);
              await t.pumpAndSettle();
              for (final k in ['move-qty', 'move-unit', 'move-from', 'move-to', 'move-save']) {
                await reach(k);
              }
            case 'Purchase form':
              await tapKey('purchase-add-line');
              for (final k in ['purchase-supplier', 'purchase-line-item-1', 'purchase-line-qty-1', 'purchase-submit']) {
                await reach(k);
              }
            case 'Approval rules + rule dialog':
              await tapKey('rule-add');
              for (final k in ['rule-kind', 'rule-min', 'rule-role', 'rule-save']) {
                await reach(k);
              }
            case 'Money: payments':
              await tab(3);
              await reach('payment-pay1');

              await reach('money-add-payment');
            case 'Money: budgets + budget dialog':
              await tab(4);
              await tapKey('money-add-budget');
              await reach('budget-amount');
              await reach('budget-save');
            case 'Money: dues':
              await tab(5);
              expect(find.byKey(const Key('dues-list')), findsOneWidget);
            case 'Payment form':
              for (final k in ['payment-party', 'payment-amount', 'alloc-p1', 'alloc-s1', 'payment-save']) {
                await reach(k);
              }
            case 'Sale form':
              await reach('sale-market-hint');
              await tapKey('sale-transport');
              await tapKey('sale-add-line');
              for (final k in ['sale-buyer', 'sale-lot', 'sale-qty', 'sale-discount', 'sale-freight', 'sale-save']) {
                await reach(k);
              }
            case 'Sale + return dialog':
              await reach('sale-add-complaint');
              await tapKey('sale-return-sl1');
              for (final k in ['return-qty', 'return-credit', 'return-save']) {
                await reach(k);
              }
            case 'Lot actions: merge dialog':
              await tapKey('lot-actions');
              await t.tap(find.text(lang == 'hi' ? 'लॉट मिलाएँ' : 'Merge lots').last);
              await t.pumpAndSettle();
              await reach('merge-save');
            case 'Lot label with QR':
              await tapKey('lot-actions');
              await t.tap(find.text(lang == 'hi' ? 'लेबल' : 'Label').last);
              await t.pumpAndSettle();
              await reach('lot-qr');
          }
          if (p.key.startsWith('B7 tab: ')) {
            final (tab, fab) = switch (p.key.substring(8)) {
              'certifications' => (5, 'records-add-certs'),
              'inspections' => (6, 'records-add-inspections'),
              'risks' => (7, 'records-add-risks'),
              'cover plans' => (10, 'records-add-cover'),
              'breakdowns' => (4, ''),
              'water' => (5, 'irrigation-add'),
              'lab tests' => (6, 'test-add'),
              _ => (1, ''),
            };
            await t.ensureVisible(find.byType(Tab).at(tab));
            await t.pumpAndSettle();
            await t.ensureVisible(find.byType(Tab).at(tab));
            await t.pumpAndSettle();
            await t.tap(find.byType(Tab).at(tab));
            await t.pumpAndSettle();
            if (fab.isNotEmpty) expect(find.byKey(Key(fab)).hitTestable(), findsOneWidget, reason: fab);
          }
          if (p.key == 'Animals tab') {
            expect(find.byKey(const Key('livestock-add-animal')).hitTestable(), findsOneWidget);
            expect(find.byKey(const Key('animals-left')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Animals tab: groups') {
            await t.tap(find.byKey(const Key('tab-groups')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('livestock-add-group')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Animal page') {
            expect(find.byKey(const Key('animal-record')).hitTestable(), findsOneWidget);
            for (final k in ['withheld-meat_withheld', 'animal-health', 'animal-breeding', 'animal-move', 'animal-sensor', 'animal-exit',
                'animal-numbers', 'number-lactation_yield', 'event-ev3', 'event-ev2']) {
              await t.scrollUntilVisible(find.byKey(Key(k)), 150, scrollable: find.byType(Scrollable).first);
              await t.pumpAndSettle();
            }
            // scrolled to the end: the last history row sits above the Record button
            await t.drag(find.byType(Scrollable).first, const Offset(0, -2000));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('event-ev2')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Animals tab: due') {
            await t.ensureVisible(find.byKey(const Key('tab-due')));
            await t.pumpAndSettle();
            await t.tap(find.byKey(const Key('tab-due')));
            await t.pumpAndSettle();
            await t.ensureVisible(find.byKey(const Key('due-d1')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('due-d1')).hitTestable(), findsOneWidget);
            await t.scrollUntilVisible(find.byKey(const Key('due-birth-an12')), 200, scrollable: _vertical);
            await t.pumpAndSettle();
            await t.drag(_vertical, const Offset(0, -3000));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('due-birth-an12')).hitTestable(), findsOneWidget, reason: 'last row not cut off');
          }
          // in the open form / sheet (the newest route's vertical list)
          Future<void> reachTop(String k) async {
            final f = find.byKey(Key(k));
            if (f.evaluate().isEmpty) {
              final top = find.byWidgetPredicate((w) => w is Scrollable && w.axisDirection == AxisDirection.down).last;
              await t.scrollUntilVisible(f, 120, scrollable: top, maxScrolls: 60);
            }
            await t.ensureVisible(f);
            await t.pumpAndSettle();
            expect(f.hitTestable(), findsOneWidget, reason: k);
          }
          if (p.key == 'Animal page: health form') {
            await tapKey('animal-health');
            for (final k in ['health-form-item_id', 'health-form-meat_withdrawal_days', 'health-form-save']) {
              await reachTop(k);
            }
          }
          if (p.key == 'Animal page: breeding + birth form') {
            await tapKey('animal-breeding');
            for (final k in ['breed-service', 'breed-pregnancy_check', 'breed-birth', 'breed-dry_off']) {
              await reachTop(k);
            }
            await t.tap(find.byKey(const Key('breed-birth')));
            await t.pumpAndSettle();
            for (final k in ['birth-form-tag1', 'birth-form-name2', 'birth-form-save']) {
              await reachTop(k);
            }
          }
          if (p.key == 'Group page: animals + selection') {
            await t.scrollUntilVisible(find.byKey(const Key('animal-an1')), 150, scrollable: _vertical);
            await t.pumpAndSettle();
            await t.ensureVisible(find.byKey(const Key('animal-an1')));
            await t.pumpAndSettle();
            await t.longPress(find.byKey(const Key('animal-an1')));
            await t.pumpAndSettle();
            await t.drag(_vertical, const Offset(0, 3000)); // back to the top: "Select all"
            await t.pumpAndSettle();
            for (final k in ['select-all', 'bulk-record', 'bulk-move', 'bulk-exit', 'bulk-sell', 'selection-clear']) {
              expect(find.byKey(Key(k)).hitTestable(), findsOneWidget, reason: k);
            }
            await t.tap(find.byKey(const Key('select-all')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('bulk-exit')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Group page: add several') {
            await t.scrollUntilVisible(find.byKey(const Key('group-add-several')), 150, scrollable: _vertical);
            await t.pumpAndSettle();
            await t.tap(find.byKey(const Key('group-add-several')));
            await t.pumpAndSettle();
            await t.enterText(find.byKey(const Key('bulk-count')), '250000');
            await t.pumpAndSettle();
            await t.ensureVisible(find.byKey(const Key('bulk-save')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('bulk-save')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Production session') {
            expect(find.byKey(const Key('session-save')).hitTestable(), findsOneWidget);
            expect(find.byKey(const Key('session-total')), findsOneWidget);
            await t.scrollUntilVisible(find.byKey(const Key('qty-an1')), 100, scrollable: _vertical);
            await t.pumpAndSettle();
            await t.enterText(find.byKey(const Key('qty-an1')), '12.5');
            await t.pumpAndSettle();
            await t.scrollUntilVisible(find.byKey(const Key('qty-an20')), 150, scrollable: _vertical);
            await t.pumpAndSettle();
            expect(find.byKey(const Key('qty-an20')).hitTestable(), findsOneWidget);
            expect(find.byKey(const Key('session-save')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Group page: production') {
            await t.ensureVisible(find.byKey(const Key('group-tab-production')));
            await t.pumpAndSettle();
            await t.tap(find.byKey(const Key('group-tab-production')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('group-session')).hitTestable(), findsOneWidget);
            await t.scrollUntilVisible(find.byKey(const Key('prod-pr4')), 150, scrollable: _vertical);
            await t.pumpAndSettle();
            expect(find.byKey(const Key('prod-pr4')).hitTestable(), findsOneWidget);
          }
          if (p.key.startsWith('Group page: feed') || p.key == 'Group page: give feed form') {
            await t.ensureVisible(find.byKey(const Key('group-tab-feed')));
            await t.pumpAndSettle();
            await t.tap(find.byKey(const Key('group-tab-feed')));
            await t.pumpAndSettle();
            if (p.key == 'Group page: give feed form') {
              await t.tap(find.byKey(const Key('group-feed')));
              await t.pumpAndSettle();
              expect(find.byKey(const Key('feed-form-save')).hitTestable(), findsOneWidget);
              await t.scrollUntilVisible(find.byKey(const Key('feed-form-notes')), 150,
                  scrollable: find.descendant(of: find.byType(ListView), matching: find.byType(Scrollable)).first);
              await t.pumpAndSettle();
              expect(find.byKey(const Key('feed-form-notes')).hitTestable(), findsOneWidget);
            } else {
              expect(find.byKey(const Key('group-feed')).hitTestable(), findsOneWidget);
              await t.scrollUntilVisible(find.byKey(const Key('number-fcr')), 150, scrollable: _vertical); // M12-B5
              await t.pumpAndSettle();
              await t.scrollUntilVisible(find.byKey(const Key('fed-fa4')), 150, scrollable: _vertical);
              await t.pumpAndSettle();
              await t.drag(_vertical, const Offset(0, -3000));
              await t.pumpAndSettle();
              expect(find.byKey(const Key('fed-fa4')).hitTestable(), findsOneWidget);
            }
          }
          if (p.key == 'Animals tab: pastures') {
            await t.ensureVisible(find.byKey(const Key('tab-pastures')));
            await t.pumpAndSettle();
            await t.tap(find.byKey(const Key('tab-pastures')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('pasture-pa1')).hitTestable(), findsOneWidget);
            await t.scrollUntilVisible(find.byKey(const Key('pasture-pa8')), 150, scrollable: _vertical);
            await t.drag(_vertical, const Offset(0, -3000));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('pasture-pa8')).hitTestable(), findsOneWidget);
          }
          if (_livestockForms[p.key] case final f?) {
            for (final k in f.before) {
              if (k.startsWith('long:')) {
                final row = k.substring(5);
                await t.scrollUntilVisible(find.byKey(Key(row)), 150, scrollable: _vertical);
                await t.pumpAndSettle();
                await t.ensureVisible(find.byKey(Key(row)));
                await t.pumpAndSettle();
                await t.longPress(find.byKey(Key(row)));
                await t.pumpAndSettle();
                await t.drag(_vertical, const Offset(0, 3000));
                await t.pumpAndSettle();
              } else {
                await tapKey(k);
              }
            }
            for (final k in f.reach) {
              await reachTop(k);
            }
          }
          if (p.key == 'Withdrawal reason dialog') {
            await t.tap(find.byKey(const Key('open-dialog')));
            await t.pumpAndSettle();
            await reachTop('withdrawal-reason');
            await reachTop('withdrawal-reason-save');
          }
          if (p.key == 'Group page: history') {
            await t.ensureVisible(find.byKey(const Key('group-tab-history')));
            await t.pumpAndSettle();
            await t.tap(find.byKey(const Key('group-tab-history')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('event-ev1')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Record form (all field kinds)') {
            expect(find.byKey(const Key('form-save')).hitTestable(), findsOneWidget);
            await t.scrollUntilVisible(
              find.byKey(const Key('form-backups')),
              120,
              scrollable: find.descendant(of: find.byType(ListView), matching: find.byType(Scrollable)).first,
            );
            await t.pumpAndSettle();
            expect(find.byKey(const Key('form-backups')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Device page (controller)') {
            await t.ensureVisible(find.byKey(const Key('device-bounds-moisture_15')));
            await t.pumpAndSettle();
            await t.tap(find.byKey(const Key('device-bounds-moisture_15')));
            await t.pumpAndSettle();
            expect(find.byKey(const Key('bounds-save')).hitTestable(), findsOneWidget);
          }
          if (p.key == 'Search') {

            await t.tap(find.byKey(const Key('insights-search')));
            await t.pumpAndSettle();
            await t.enterText(find.byType(TextField), 'north');
            await t.pumpAndSettle();
            expect(find.byKey(const Key('search-field-North orchard terrace block 12')).hitTestable(), findsOneWidget);
          }
          expect(t.takeException(), isNull);
        });
      }
    }
  }
}

const _longRole = 'Orchard supervisor (north block, night irrigation and spraying)';

class _Team extends FakeTeam {
  @override
  Future<PageData<Member>> members(ListQuery q, String? cursor) async => PageData([
    Member({'id': 'u1', 'name': 'Rameshwar Prasad Vishwakarma', 'username': 'greenacre.rameshwarprasad', 'role_id': 'r0',
      'role_name': 'Owner', 'is_owner': true, 'title': _long, 'version': 1}),
    Member({'id': 'u2', 'name': 'Ravi', 'username': 'greenacre.ravi', 'role_id': 'r2', 'role_name': _longRole,
      'must_change_password': true, 'version': 1}),
  ]);
  @override
  Future<List<Role>> roles() async => [
    ...FakeTeam.roleList,
    Role({'id': 'r2', 'name': _longRole, 'permissions': ['activities.view'], 'see_money': true, 'visibility': 'assigned',
      'members': 12, 'version': 1}),
  ];
  @override
  Future<Map<String, dynamic>> org() async => {
    'code': 'greenacre', 'version': 2, 'overrides': <String, dynamic>{},
    'format': {'area_unit': 'guntha', 'date_format': 'dd/MM/yyyy', 'time_format': 12},
  };
}

class _SettingsHost extends ConsumerWidget {
  const _SettingsHost();
  @override
  Widget build(BuildContext context, WidgetRef ref) => Scaffold(
    body: Center(
      child: TextButton(key: const Key('open-settings'), onPressed: () => showOrgSettings(context, ref), child: const Text('open')),
    ),
  );
}

// ---------------------------------------------------------------- M10c-B7 fakes

const _b7Inspection = {'id': 'i1', 'date': '2026-12-01', 'authority': _long, 'findings': _long, 'version': 1};

const _b7Fields = [
  rf.FieldSpec('title', _long, rf.FieldKind.text, required: true),
  rf.FieldSpec('notes', 'Notes', rf.FieldKind.multiline, helper: _long),
  rf.FieldSpec('qty', 'Quantity', rf.FieldKind.number),
  rf.FieldSpec('date', 'Date', rf.FieldKind.date),
  rf.FieldSpec('sev', 'Severity', rf.FieldKind.choice, options: [('a', _long), ('b', 'B')]),
  rf.FieldSpec('closed', _long, rf.FieldKind.toggle, helper: _long),
  rf.FieldSpec('steps', 'Checklist', rf.FieldKind.lines),
  rf.FieldSpec('backups', 'Backups', rf.FieldKind.refs, options: [('u1', _long), ('u2', 'Ravi'), ('u3', 'Sita')]),
];

const _b7Initial = {'title': _long, 'qty': 12.5, 'date': '2026-12-07', 'sev': 'a', 'closed': true, 'backups': ['u1', 'u3'], 'version': 1};

typedef _Form = ({Widget Function() page, List<String> before, List<String> reach});

/// M12-B6: livestock forms/dialogs: the page, what to tap to open it ('long:KEY' long-presses a row to select),
/// and what must be reachable inside it.
final Map<String, _Form> _livestockForms = {
  'Animals tab: add animal form': (page: () => const LivestockPage(), before: ['livestock-add-animal'], reach: ['animal-form-save']),
  'Animals tab: add group form': (page: () => const LivestockPage(), before: ['tab-groups', 'livestock-add-group'],
    reach: ['group-form-save']),
  'Animal page: record form': (page: () => const AnimalPage(animalId: 'an1'), before: ['animal-record'], reach: ['event-form-save']),
  'Animal page: move form': (page: () => const AnimalPage(animalId: 'an1'), before: ['animal-move'], reach: ['move-form-save']),
  'Animal page: exit form': (page: () => const AnimalPage(animalId: 'an1'), before: ['animal-exit'], reach: ['exit-form-save']),
  'Animal page: sensor dialog': (page: () => const AnimalPage(animalId: 'an1'), before: ['animal-sensor'], reach: ['attach-dv1']),
  'Group page: record form': (page: () => const GroupPage(groupId: 'g1'), before: ['group-record'], reach: ['event-form-save']),
  'Group page: add animal form': (page: () => const GroupPage(groupId: 'g1'), before: ['group-add-animal'],
    reach: ['animal-form-save']),
  'Group page: bulk record form': (page: () => const GroupPage(groupId: 'g1'), before: ['long:animal-an1', 'bulk-record'],
    reach: ['bulk-event-form-save']),
  'Group page: bulk move form': (page: () => const GroupPage(groupId: 'g1'), before: ['long:animal-an1', 'bulk-move'],
    reach: ['move-form-save']),
  'Group page: bulk exit form': (page: () => const GroupPage(groupId: 'g1'), before: ['long:animal-an1', 'bulk-exit'],
    reach: ['exit-form-save']),
  'Group page: bulk sell form': (page: () => const GroupPage(groupId: 'g1'), before: ['long:animal-an1', 'bulk-sell'],
    reach: ['sell-form-save']),
  'Group page: milk record form': (page: () => const GroupPage(groupId: 'g1'),
    before: ['group-tab-production', 'group-record-production'], reach: ['prod-form-save']),
  'Group page: sell by count form': (page: () => const GroupPage(groupId: 'g2'),
    before: ['group-tab-production', 'group-sell-count'], reach: ['sell-form-count', 'sell-form-save']),
  'Group page: ration form': (page: () => const GroupPage(groupId: 'g1'), before: ['group-tab-feed', 'group-ration'],
    reach: ['ration-form-save']),
  'Group page: graze form': (page: () => const GroupPage(groupId: 'g1'), before: ['group-tab-feed', 'group-graze'],
    reach: ['graze-form-save']),
};

class _DialogHost extends StatelessWidget {
  const _DialogHost();
  @override
  Widget build(BuildContext context) => Scaffold(
    body: Center(
      child: TextButton(
        key: const Key('open-dialog'),
        onPressed: () => askWithdrawalReason(context,
            'Meat withdrawal: Ivermectin given on 2026-12-01 to Lakshmi (IN-27-0412-0001), meat safe from 2026-12-29 $_long'),
        child: const Text('open'),
      ),
    ),
  );
}

// M13-B5: a nursery batch with long names and every kind of log
Map<String, dynamic> _nurseryRow() => {
  'id': 'nb1', 'code': 'NUR26-0042', 'status': 'active', 'farm_name': _long, 'feature_name': _long, 'crop_name': 'Tomato',
  'crop_id': 'c1', 'variety_name': 'Arka Rakshak hybrid (triple disease resistant)', 'sown_on': '2026-10-01', 'trays': 1250,
  'cells_per_tray': 98, 'sown': 122500, 'germinated': 110250, 'culled': 1234, 'ready': 100000, 'transplanted': 98765, 'sold': 1234,
  'alive': 9017, 'germination_pct': 90, 'survival_pct': 90.7, 'cost': 98765432.5, 'cost_per_seedling': 987.6543, 'version': 7,
  'logs': [
    for (final (i, k) in ['input', 'germinated', 'culled', 'transplanted', 'sold', 'cost', 'stage'].indexed)
      {'id': 'nl$i', 'kind': k, 'date': '2026-10-0${i + 1}', 'qty': k == 'input' || k == 'cost' || k == 'stage' ? null : 98765,
        'item_name': k == 'input' ? 'Hybrid tomato seed $_long' : null, 'item_qty': k == 'input' ? 1234.5 : null,
        'crop_batch_name': k == 'transplanted' ? _long : null, 'lot_code': k == 'sold' ? 'L261003-0042' : null,
        'amount': k == 'input' || k == 'cost' ? 98765432.5 : null, 'stage': k == 'stage' ? 'Four true leaves, hardening' : '',
        'notes': _long},
  ],
};

class _Entity extends EntityApi {
  _Entity() : super(Dio());

  static Map<String, dynamic> _items(List<Map<String, dynamic>> xs) => {'items': xs, 'next_cursor': null, 'has_more': false};

  @override
  Future<PageData<ApiRow>> list(String path, ListQuery q, String? cursor) async =>
      PageData.fromJson(_answer(path), ApiRow.new);

  Map<String, dynamic> _answer(String path) {
    final base = Uri.parse(path).path;
    return switch (base) {
      '/v1/devices' => _items([
        {'id': 'dv1', 'name': 'Neck collar $_long', 'version': 1, 'model': {'code': 'livestock_collar'}},
        {'id': 'dv2', 'name': 'Milk meter stall 4', 'version': 1, 'model': {'code': 'milk_meter'}, 'target_id': 'an1'},
      ]),
      '/v1/certifications' => _items([
        {'id': 'c1', 'body': _long, 'number': 'NPOP/2026/000123456789', 'valid_to': '2027-03-31', 'scope': _long},
      ]),
      '/v1/inspections' => _items([
        {'id': 'i1', 'date': '2026-12-01', 'authority': _long, 'closed': false, 'corrective_open': 3},
      ]),
      '/v1/inspection-findings' => _items([
        {'id': 'f1', 'description': _long, 'severity': 'major', 'clause': '4.2.1 (b) spray records', 'due_date': '2026-12-31',
          'corrective_status': 'in_progress'},
      ]),
      '/v1/risks' => _items([
        {'id': 'r1', 'description': _long, 'score': 20, 'review_on': '2027-01-15'},
      ]),
      '/v1/cover-plans' => _items([
        {'id': 'cp1', 'user_name': 'Rameshwar Prasad Vishwakarma', 'backup_names': [_long, 'Ravi', 'Sita']},
      ]),
      '/v1/breakdowns' => _items([
        {'id': 'b1', 'asset_name': _long, 'description': _long, 'date': '2026-12-05', 'severity': 'stopped', 'status': 'open',
          'repair_cost': 125000},
      ]),
      '/v1/irrigation' => _items([
        {'id': 'ir1', 'place': _long, 'litres': 1250000, 'done_at': '2026-12-06T06:00:00Z'},
      ]),
      '/v1/water-sources' => _items([
        {'id': 'w1', 'name': _long, 'fields': [{'name': _long}], 'meters': [{'name': 'Borewell flow meter', 'last_value': 123456.7, 'unit': 'kl'}]},
      ]),
      // M13-B7
      '/v1/visits' => _items([
        {'id': 'v1', 'name': _long, 'organisation': _long, 'farm_name': _long, 'people_count': 12, 'vehicle_no': 'MH12AB1234',
          'in_at': '2026-12-10T04:30:00Z', 'out_at': null, 'overstay': true, 'checklist': {'safety_briefing': true}, 'version': 1},
        {'id': 'v2', 'name': 'Asha', 'farm_name': 'North', 'people_count': 1, 'in_at': '2026-12-11T04:30:00Z',
          'out_at': '2026-12-11T06:00:00Z', 'overstay': false, 'checklist': {}, 'version': 2},
      ]),
      // M13-B6
      '/v1/utility-bills' => _items([
        {'id': 'eb1', 'meter_id': 'm1', 'meter_name': '$_long pump electricity meter', 'provider_id': 'pa1', 'period_from': '2026-11-01',
          'period_to': '2026-11-30', 'units_billed': 123456, 'units_metered': 100000, 'mismatch': true, 'mismatch_pct': 23.5,
          'total': 1234567.5, 'paid': 0, 'status': 'unpaid', 'version': 1},
        {'id': 'eb2', 'meter_id': 'm1', 'meter_name': 'Grid', 'period_from': '2026-10-01', 'period_to': '2026-10-31',
          'units_billed': 300, 'units_metered': 300, 'mismatch': false, 'total': 2260, 'paid': 2260, 'status': 'paid', 'version': 1},
      ]),
      '/v1/meters' => _items([
        {'id': 'm1', 'kind': 'electricity', 'name': '$_long pump electricity meter'},
      ]),
      '/v1/market-prices' => _items([
        {'id': 'mp1', 'crop_id': 'c1', 'crop_name': 'Mango Alphonso (Hapus)', 'market': 'Agricultural Produce Market Committee, Vashi',
          'variety': _long, 'date': '2026-12-06', 'min': 1234567, 'max': 2345678.5, 'modal': 1999999.25, 'unit': 'quintal', 'shared': false,
          'version': 1},
        {'id': 'mp2', 'crop_id': 'c1', 'crop_name': 'Mango', 'market': 'Pune', 'date': '2026-12-05', 'modal': 5000, 'unit': 'quintal',
          'shared': true, 'source': 'api', 'version': 1},
      ]),
      '/v1/market-prices/hint' => {
        'hint': {'modal': 1999999.25, 'unit': 'quintal', 'per_unit': 1999999.25, 'market': 'Agricultural Produce Market Committee, Vashi',
          'date': '2026-12-06', 'source': 'manual', 'shared': false},
      },
      '/v1/insights/solar/a1' => {
        'applicable': true, 'lifetime_kwh': 1234567.5, 'projected_lifetime_kwh': 98765432.1, 'monthly_savings': 123456.78,
        'net_cost': 12345678, 'subsidy': 1234567, 'payback_months': 123.4, 'roi_pct': 456.7, 'months': [],
        'missing': ['export_meter', 'useful_life'],
      },
      '/v1/lab-tests' => _items([
        {'id': 't1', 'kind': 'soil', 'target_name': _long, 'date': '2026-11-20', 'results': {'N': 120, 'P': 18.5, 'K': 240, 'pH': 7.8, 'OC': 0.45},
          'next_due': '2027-11-20'},
      ]),
      '/v1/assets/a1' => {
        'id': 'a1', 'name': _long, 'status': 'in_repair', 'hour_meter': 12345.5, 'serial': 'SN-0000000000000000001',
        'registration_no': 'MH-12-AB-1234', 'purchase_on': '2022-04-01', 'cost': 1250000, 'book_value': 937500,
        'depreciation_per_year': 125000, 'warranty_until': '2027-04-01', 'insurance_until': '2026-12-31', 'version': 1,
        'plans': [{'id': 'p1', 'name': _long, 'due': true, 'hours_left': -12, 'due_on': '2026-12-01'}],
      },
      '/v1/meters/m1' => {'id': 'm1', 'name': _long, 'kind': 'electricity', 'unit': 'kWh', 'alert_min': 1, 'alert_max': 99999, 'version': 1},
      '/v1/meters/m1/rollup' => {
        'cumulative': true, 'total': 12345.6,
        'items': [for (var i = 1; i <= 30; i++) {'bucket': '2026-11-${i.toString().padLeft(2, '0')}', 'delta': i * 13.3}],
      },
      '/v1/meters/m1/readings' => _items([
        {'id': 'rd1', 'value': 123456.789, 'ts': '2026-12-07T05:30:00Z', 'source': 'manual'},
      ]),
      '/v1/devices/d1' => {
        'id': 'd1', 'name': _long, 'ext_id': '70b3d57ed0000001', 'status': 'active', 'battery': 87, 'last_seen': '2026-12-07T05:30:00Z',
        'version': 1, 'model': {'vendor': 'Generic', 'model': 'Valve controller with flow meter', 'actuator': true},
        'meters': [{'id': 'm1', 'metric_key': 'moisture_15', 'name': _long, 'unit': '%', 'last_value': 34.5, 'alert_min': 20, 'alert_max': 45}],
      },
      '/v1/interlocks' => _items([
        {'id': 'il1', 'name': _long, 'kind': 'stop', 'op': 'below', 'value': 0.5, 'meter': {'name': 'Tank level'}, 'active': true},
      ]),
      '/v1/commands' => _items([
        {'id': 'cmd1', 'command': 'open', 'status': 'acked', 'requested_at': '2026-12-07T05:30:00Z', 'source': 'app', 'interlock_name': _long},
      ]),
      '/v1/nursery-batches' => _items([_nurseryRow()]),
      '/v1/nursery-batches/nb1' => _nurseryRow(),
      '/v1/incidents/in1' => {
        'id': 'in1', 'date': '2026-12-08', 'kind': 'weather', 'event': 'heavy_rain', 'severity': 'critical', 'start_on': '2026-12-08',
        'end_on': '2026-12-10', 'description': _long, 'impact_count': 2, 'impact_loss': 98765432.5, 'version': 2,
      },
      '/v1/incident-impacts' => {
        'items': [
          for (final (i, tt) in [(1, 'field'), (2, 'crop_batch')].indexed.map((e) => e.$2))
            {'id': 'im$i', 'incident_id': 'in1', 'incident_date': '2026-12-08', 'incident_event': 'heavy_rain', 'target_type': tt,
              'target_id': 'f$i', 'target_name': _long, 'area_pct': 33.33, 'qty_lost': 12345.5, 'unit': 'quintal',
              'est_loss': i == 1 ? 98765432.5 : null, 'est_source': i == 1 ? 'sales' : null, 'notes': _long, 'version': 1},
        ],
        'weather': [
          for (var d = 8; d <= 10; d++) {'date': '2026-12-${d.toString().padLeft(2, '0')}', 'tmin': -2.5, 'tmax': 44.5, 'rain_mm': 204.5, 'wind': 27.5},
        ],
        'claims': [{'id': 'fr1', 'title': 'PMFBY $_long', 'status': 'claimed', 'kind': 'insurance'}],
      },
      '/v1/ask/settings' => {'available': true, 'enabled': true, 'used_today': 12, 'daily_limit': 50, 'model': 'claude-opus-5-5'},
      '/v1/vendor-connections' => _items([
        {'id': 'vc1', 'name': _long, 'devices': 12, 'active': false, 'last_status': 'failed', 'last_error': _long, 'version': 1},
      ]),
      '/v1/ingest-keys' => _items([
        {'id': 'k1', 'name': _long, 'network': 'chirpstack', 'downlink_url': 'https://ns.example/api', 'last_used_at': '2026-12-07T05:30:00Z'},
      ]),
      '/v1/insights/months' => {
        'items': [
          for (var m = 1; m <= 12; m++)
            {'month': '2026-${m.toString().padLeft(2, '0')}', 'metrics': {'energy_kwh': {'value': m * 120.5, 'unit': 'kWh'}, 'labour_hours': {'value': m * 40, 'unit': 'h'}}},
        ],
      },
      _ => _items(const []),
    };
  }

  @override
  Future<Map<String, dynamic>> get(String path, [Map<String, dynamic>? q]) async => _answer(path);
  @override
  Future<rf.FieldOptions> options(String path, String Function(Map<String, dynamic>) label, {String id = 'id'}) async =>
      const [('o1', _long)];
  @override
  Future<rf.FieldOptions> lookups(String list, String lang) async => const [('l1', _long)];
  @override
  Future<rf.FieldOptions> members() async => const [('u1', _long)];
}

// Drives the Books page to the state named in the matrix and checks its main control can be reached.
Future<void> _books(WidgetTester t, String what) async {
  Future<void> tap(Finder f) async {
    await t.ensureVisible(f);
    await t.pumpAndSettle();
    await t.tap(f);
    await t.pumpAndSettle();
  }

  // lazy lists: scroll the innermost scrollable until the widget is built and on screen
  Future<void> reach(Finder f) async {
    if (f.evaluate().isEmpty) {
      final lists = find.byWidgetPredicate((w) => w is Scrollable && w.axisDirection == AxisDirection.down).hitTestable();
      await t.scrollUntilVisible(f, 150, scrollable: lists.last);
    }
    await t.ensureVisible(f);
    await t.pumpAndSettle();
  }

  Future<void> tab(String key) => tap(find.byKey(Key('books-tab-$key')));
  Future<void> report(String key) async {
    await tap(find.byKey(const Key('books-report')));
    await t.tap(find.byKey(Key('report-$key')).last);
    await t.pumpAndSettle();
  }

  switch (what) {
    case 'trial balance':
      expect(find.byKey(const Key('tb-1400')), findsOneWidget);
      await t.ensureVisible(find.byKey(const Key('books-difference')));
    case 'profit and loss':
      await report('pl');
      await t.ensureVisible(find.byKey(const Key('books-net')));
    case 'balance sheet':
      await report('bs');
      await t.ensureVisible(find.byKey(const Key('books-difference')));
    case 'cash book':
      await report('cash');
    case 'journal':
      await tab('journal');
      expect(find.byKey(const Key('journal-J26-00000')), findsOneWidget);
      expect(find.byKey(const Key('books-add-journal')).hitTestable(), findsOneWidget);
    case 'journal entry':
      await tab('journal');
      await tap(find.byKey(const Key('journal-J26-00000')));
      await reach(find.byKey(const Key('journal-reverse')));
      expect(find.byKey(const Key('journal-reverse')).hitTestable(), findsOneWidget);
    case 'new journal':
      await tab('journal');
      await tap(find.byKey(const Key('books-add-journal')));
      await reach(find.byKey(const Key('journal-add-line')));
      await tap(find.byKey(const Key('journal-add-line')));
      await reach(find.byKey(const Key('journal-account-2')));
      expect(find.byKey(const Key('journal-save')).hitTestable(), findsOneWidget);
    case 'accounts':
      await tab('accounts');
      await reach(find.byKey(const Key('account-1400')));
    case 'account dialog':
      await tab('accounts');
      await reach(find.byKey(const Key('account-6001')));
      await tap(find.byKey(const Key('account-6001')));
      await tap(find.byKey(const Key('account-edit')));
      await t.ensureVisible(find.byKey(const Key('account-save')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('account-save')).hitTestable(), findsOneWidget);
    case 'periods':
      await tab('periods');
      expect(find.byKey(const Key('period-lock-FY 2026-27')).hitTestable(), findsOneWidget);
    case 'add period':
      await tab('periods');
      await tap(find.byKey(const Key('books-add-period')));
      await t.ensureVisible(find.byKey(const Key('period-save')));
      await t.pumpAndSettle();
      expect(find.byKey(const Key('period-save')).hitTestable(), findsOneWidget);
  }
}

// Drives the loans screens to the state named in the matrix and checks the save / main control can be reached.
Future<void> _loans(WidgetTester t, String what) async {
  Future<void> tap(Finder f) async {
    await t.ensureVisible(f);
    await t.pumpAndSettle();
    await t.tap(f);
    await t.pumpAndSettle();
  }

  // lazy lists: scroll the innermost scrollable until the widget is built and on screen
  Future<void> reach(Finder f) async {
    if (f.evaluate().isEmpty) {
      final lists = find.byWidgetPredicate((w) => w is Scrollable && w.axisDirection == AxisDirection.down).hitTestable();
      await t.scrollUntilVisible(f, 150, scrollable: lists.last);
    }
    await t.ensureVisible(f);
    await t.pumpAndSettle();
    expect(f.hitTestable(), findsOneWidget);
  }

  Future<void> tapAt(Finder f) async {
    await reach(f);
    await t.tap(f);
    await t.pumpAndSettle();
  }

  switch (what) {
    case 'list':
      expect(find.byKey(const Key('loan-ln1')), findsOneWidget);
      expect(find.byKey(const Key('loans-add')).hitTestable(), findsOneWidget);
    case 'loan form':
      await tap(find.byKey(const Key('loans-add')));
      await tap(find.byKey(const Key('loan-preview')));
      await reach(find.byKey(const Key('loan-save')));
    case 'finance':
      await tap(find.byKey(const Key('loans-tab-finance')));
      expect(find.byKey(const Key('finance-f0')), findsOneWidget);
      expect(find.byKey(const Key('finance-add')).hitTestable(), findsOneWidget);
    case 'finance form':
      await tap(find.byKey(const Key('loans-tab-finance')));
      await tap(find.byKey(const Key('finance-f0')));
      await reach(find.byKey(const Key('finance-save')));
    case 'loan page':
      await reach(find.byKey(const Key('loan-repay')));
      await reach(find.byKey(const Key('loanpay-py2')));
      await reach(find.byKey(const Key('inst-14')));
    case 'new lender':
      await tap(find.byKey(const Key('loans-add')));
      await tapAt(find.byKey(const Key('party-new')));
      await reach(find.byKey(const Key('party-new-name')));
      await reach(find.byKey(const Key('party-new-save')));
    case 'repay':
      await tapAt(find.byKey(const Key('loan-repay')));
      await tap(find.byKey(const Key('loanpay-prepay')));
      await reach(find.byKey(const Key('loanpay-emi')));
      await reach(find.byKey(const Key('loanpay-save')));
    case 'receive':
      await tapAt(find.byKey(const Key('loan-receive')));
      await reach(find.byKey(const Key('loanpay-save')));
  }
}

// Drives the procurement screens to the state named in the matrix and checks the main controls can be reached.
Future<void> _procure(WidgetTester t, String what) async {
  Future<void> reach(Finder f) async {
    if (f.evaluate().isEmpty) {
      final lists = find.byWidgetPredicate((w) => w is Scrollable && w.axisDirection == AxisDirection.down).hitTestable();
      await t.scrollUntilVisible(f, 150, scrollable: lists.last);
    }
    await t.ensureVisible(f);
    await t.pumpAndSettle();
    expect(f.hitTestable(), findsOneWidget, reason: '$f');
  }

  Future<void> tapAt(Finder f) async {
    await reach(f);
    await t.tap(f);
    await t.pumpAndSettle();
  }

  Future<void> tab(int i) async {
    await t.ensureVisible(find.byType(Tab).at(i));
    await t.pumpAndSettle();
    await t.tap(find.byType(Tab).at(i));
    await t.pumpAndSettle();
  }

  switch (what) {
    case 'requests':
      await tab(1);
      await reach(find.byKey(const Key('request-pr1')));
      await reach(find.byKey(const Key('request-rfq-pr1')));
      expect(find.byKey(const Key('stock-new-request')).hitTestable(), findsOneWidget);
    case 'RFQs':
      await tab(2);
      await reach(find.byKey(const Key('rfq-rf1')));
      expect(find.byKey(const Key('stock-new-rfq')).hitTestable(), findsOneWidget);
    case 'request form':
      await reach(find.byKey(const Key('pc-line-item-1')));
      await reach(find.byKey(const Key('request-save')));
    case 'RFQ form':
      await reach(find.byKey(const Key('rfq-supplier-pa2')));
      await reach(find.byKey(const Key('rfq-save')));
    case 'RFQ page':
      await reach(find.byKey(const Key('cmp-rl2')));
      await reach(find.byKey(const Key('quote-award-$_supLong 0')));
      await reach(find.byKey(const Key('rfq-po-p2')));
    case 'quote form':
      await tapAt(find.byKey(const Key('rfq-add-quote')));
      await reach(find.byKey(const Key('quote-price-2')));
      await reach(find.byKey(const Key('quote-save')));
    case 'award dialog':
      await tapAt(find.byKey(const Key('quote-award-$_supLong 1')));
      await reach(find.byKey(const Key('award-reason')));
      await reach(find.byKey(const Key('award-ok')));
    case 'PO page':
      await reach(find.byKey(const Key('po-receive')));
      await reach(find.byKey(const Key('po-close')));
      await reach(find.byKey(const Key('review-edit-GRN26-002')));
    case 'goods receipt':
      await tapAt(find.byKey(const Key('po-receive')));
      await reach(find.byKey(const Key('grn-rej-2')));
      await reach(find.byKey(const Key('grn-save')));
    case 'review dialog':
      await tapAt(find.byKey(const Key('review-edit-GRN26-001')));
      await reach(find.byKey(const Key('review-price')));
      await reach(find.byKey(const Key('review-save')));
  }
}

// Drives the trip screens to the state named in the matrix and checks the main controls can be reached.
Future<void> _trips(WidgetTester t, String what) async {
  Future<void> reach(Finder f) async {
    if (f.evaluate().isEmpty) {
      final lists = find.byWidgetPredicate((w) => w is Scrollable && w.axisDirection == AxisDirection.down).hitTestable();
      await t.scrollUntilVisible(f, 150, scrollable: lists.last);
    }
    await t.ensureVisible(f);
    await t.pumpAndSettle();
    expect(f.hitTestable(), findsOneWidget, reason: '$f');
  }

  Future<void> tapAt(Finder f) async {
    await reach(f);
    await t.tap(f);
    await t.pumpAndSettle();
  }

  switch (what) {
    case 'list':
      await t.ensureVisible(find.byType(Tab).at(4));
      await t.pumpAndSettle();
      await t.tap(find.byType(Tab).at(4));
      await t.pumpAndSettle();
      await reach(find.byKey(const Key('trip-tr1')));
      expect(find.byKey(const Key('stock-new-trip')).hitTestable(), findsOneWidget);
    case 'form':
      for (final k in ['trip-own', 'trip-transporter', 'trip-driver', 'trip-buyer', 'trip-tmax', 'trip-save']) {
        await reach(find.byKey(Key(k)));
      }
    case 'trip page':
      for (final k in ['trip-deliver', 'trip-attach-logger', 'trip-excursion-e2', 'trip-add-load', 'trip-load-tl2', 'photo-add']) {
        await reach(find.byKey(Key(k)));
      }
    case 'deliver dialog':
      await tapAt(find.byKey(const Key('trip-deliver')));
      await reach(find.byKey(const Key('trip-ask-condition')));
      await reach(find.byKey(const Key('trip-ask-ok')));
    case 'reading dialog':
      await tapAt(find.byKey(const Key('trip-add-reading')));
      await reach(find.byKey(const Key('trip-ask-v')));
      await reach(find.byKey(const Key('trip-ask-ok')));
    case 'add lot':
      await tapAt(find.byKey(const Key('trip-add-load')));
      await reach(find.byKey(const Key('trip-lot-o2')));
    case 'attach logger':
      await tapAt(find.byKey(const Key('trip-attach-logger')));
      await reach(find.byKey(const Key('trip-device-o2')));
  }
}
