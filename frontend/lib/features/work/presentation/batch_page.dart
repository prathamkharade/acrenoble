import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/storage/local_cache.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/mini_chart.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth, EmptyState;
import '../../records/presentation/damage_labels.dart' show ImpactTile;
import '../application/work_controllers.dart';
import '../data/work_repository.dart';
import 'task_page.dart' show workRowProvider;
import 'work_fields.dart';

const batchStatuses = ['planned', 'active', 'harvesting', 'closed'];

String batchStatusLabel(AppLocalizations l, String s) => switch (s) {
  'planned' => l.batchPlanned,
  'harvesting' => l.batchHarvesting,
  'closed' => l.batchClosed,
  _ => l.batchActive,
};

/// Farms from the offline structure copy (GET /v1/sync), id → name.
Map<String, String> farmNames() {
  final store = LocalCache.getJson<Map<String, dynamic>>('sync:rows') ?? const {};
  final farms = ((store['farms'] as Map?) ?? const {}).cast<String, dynamic>();
  return {for (final f in farms.values.whereType<Map<dynamic, dynamic>>()) f['id'] as String: '${f['name'] ?? ''}'};
}

final stageLogsProvider = FutureProvider.autoDispose.family<List<WorkRow>, String>(
  (ref, batchId) => ref.read(workRepositoryProvider).children('stage_logs', {'batch_id': batchId}),
);

/// Weekly harvest kg and direct cost of one batch (GET /v1/insights/batches/:id/weeks); last copy kept offline.
final batchWeeksProvider = FutureProvider.autoDispose.family<List<Map<String, dynamic>>, String>((ref, id) async {
  final key = 'batch-weeks:$id';
  Map<String, dynamic>? d;
  try {
    d = await ref.read(entityApiProvider).get('/v1/insights/batches/$id/weeks');
    await LocalCache.putJson(key, d);
  } catch (e) {
    d = LocalCache.getJson<Map<String, dynamic>>(key);
    if (d == null || !ApiException.from(e).isOffline) rethrow;
  }
  return [for (final x in (d['items'] as List? ?? const [])) (x as Map).cast<String, dynamic>()];
});

/// Two bar charts (harvest kg, cost without see_money hidden by the server) over the batch's weeks.
class BatchWeeks extends ConsumerWidget {
  const BatchWeeks({super.key, required this.batchId});
  final String batchId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final weeks = ref.watch(batchWeeksProvider(batchId));
    final rows = weeks.value;
    if (rows == null) return const SizedBox.shrink(); // loading, offline without a copy, or no rights
    final small = Theme.of(context).textTheme.labelLarge;
    return Card(
      key: const Key('batch-weeks'),
      child: Padding(
        padding: const EdgeInsets.all(Tokens.md),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Text(l.batchWeeks, style: Theme.of(context).textTheme.titleMedium),
            if (rows.isEmpty)
              Text(l.noBatchWeeks)
            else ...[
              const SizedBox(height: Tokens.sm),
              Text(l.harvestKgWeek, style: small),
              MiniChart(
                points: [for (final w in rows) ChartPoint('${w['week']}', w['harvest_kg'] as num?)],
                unit: 'kg',
                height: 120,
              ),
              if (rows.any((w) => w.containsKey('cost'))) ...[
                const SizedBox(height: Tokens.sm),
                Text(l.costWeek, style: small),
                MiniChart(points: [for (final w in rows) ChartPoint('${w['week']}', w['cost'] as num?)], height: 120),
              ],
            ],
          ],
        ),
      ),
    );
  }
}

/// Weather damage on the batch, or on its fields/plots while it grew there (GET /v1/incident-impacts?crop_batch_id=).
final batchDamageProvider = FutureProvider.autoDispose.family<List<Map<String, dynamic>>, String>((ref, id) async {
  final key = 'batch-damage:$id';
  Map<String, dynamic>? d;
  try {
    d = await ref.read(entityApiProvider).get('/v1/incident-impacts', {'crop_batch_id': id});
    await LocalCache.putJson(key, d);
  } catch (e) {
    d = LocalCache.getJson<Map<String, dynamic>>(key);
    if (d == null || !ApiException.from(e).isOffline) rethrow;
  }
  return [for (final x in (d['items'] as List? ?? const [])) (x as Map).cast<String, dynamic>()];
});

/// The batch's weather damage (M13-B5); nothing shown when there is none. Tapping opens the incident.
class BatchDamage extends ConsumerWidget {
  const BatchDamage({super.key, required this.batchId});
  final String batchId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final rows = ref.watch(batchDamageProvider(batchId)).value;
    if (rows == null || rows.isEmpty) return const SizedBox.shrink();
    return Column(
      key: const Key('batch-damage'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.only(top: Tokens.md, bottom: Tokens.sm),
          child: Text(AppLocalizations.of(context).dmg_title, style: Theme.of(context).textTheme.titleMedium),
        ),
        for (final x in rows)
          InkWell(
            onTap: () => context.push('/settings/records/incident/${x['incident_id']}'),
            child: ImpactTile(impact: x, showIncident: true),
          ),
      ],
    );
  }
}

/// Crop batch page (TODO 17): the batch's details (editable), its growth-stage log, and "Log stage".
class BatchPage extends ConsumerWidget {
  const BatchPage({super.key, required this.batchId});
  final String batchId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final lang = Localizations.localeOf(context).languageCode;
    final async = ref.watch(workRowProvider(('crop_batches', batchId)));
    final logs = ref.watch(stageLogsProvider(batchId));
    final stages = {
      for (final v in ref.watch(lookupListProvider('growth_stage')).value ?? const <Map<String, dynamic>>[])
        v['id']: lookupLabel(v, lang),
    };
    final r = async.value;
    return Scaffold(
      appBar: AppBar(
        title: Text(r == null || r.title.isEmpty ? l.cropBatch : r.title),
        actions: [
          if (r != null && ref.watch(canProvider('crops.edit')))
            IconButton(
              key: const Key('batch-edit'),
              tooltip: l.edit,
              icon: const Icon(Icons.edit_outlined),
              onPressed: () async {
                final saved = await Navigator.of(
                  context,
                ).push<bool>(MaterialPageRoute(builder: (_) => BatchForm(row: r), fullscreenDialog: true));
                if (saved == true) ref.invalidate(workRowProvider(('crop_batches', batchId)));
              },
            ),
        ],
      ),
      floatingActionButton: r == null || !ref.watch(canProvider('crops.create'))
          ? null
          : FloatingActionButton.extended(heroTag: null, 
              key: const Key('batch-log-stage'),
              onPressed: () => showStageLogDialog(context, ref, batchId),
              icon: const Icon(Icons.timeline),
              label: Text(l.logStage),
            ),
      body: ContentWidth(
        child: switch (async) {
          AsyncValue(value: != null) => RefreshIndicator(
            onRefresh: () async {
              ref.invalidate(stageLogsProvider(batchId));
              ref.invalidate(batchWeeksProvider(batchId));
              ref.invalidate(batchDamageProvider(batchId));
              ref.invalidate(workRowProvider(('crop_batches', batchId)));
              await ref.read(workRowProvider(('crop_batches', batchId)).future);
            },
            child: ListView(
              key: const Key('batch-detail'),
              padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, 96),
              children: [
                Card(
                  child: ListTile(
                    leading: const Icon(Icons.grass_outlined),
                    title: Text(batchStatusLabel(l, r!.status)),
                    subtitle: Text(
                      [
                        if (farmNames()[r.json['farm_id']] != null) farmNames()[r.json['farm_id']]!,
                        if (r.json['start_date'] != null) l.startedOn('${r.json['start_date']}'),
                        if (r.json['expected_harvest'] != null) l.harvestBy('${r.json['expected_harvest']}'),
                        if (r.json['year'] != null) '${r.json['year']}',
                      ].join(' · '),
                    ),
                  ),
                ),
                if ((r.json['planting_material'] as Map?)?['source'] == 'nursery')
                  Card(
                    child: ListTile(
                      key: const Key('batch-from-nursery'),
                      leading: const Icon(Icons.spa_outlined),
                      title: Text(l.nursery_fromNursery('${(r.json['planting_material'] as Map)['qty']}')),
                      subtitle: Text(
                        [
                          for (final n in ((r.json['planting_material'] as Map)['nursery'] as List? ?? const []))
                            '${(n as Map)['code']} · ${n['qty']}',
                        ].join(', '),
                      ),
                    ),
                  ),
                if (ref.watch(canProvider('reports.view'))) BatchWeeks(batchId: batchId),
                if (ref.watch(canProvider('risks.view'))) BatchDamage(batchId: batchId),
                Padding(
                  padding: const EdgeInsets.only(top: Tokens.md, bottom: Tokens.sm),
                  child: Text(l.stageLog, style: Theme.of(context).textTheme.titleMedium),
                ),
                ...switch (logs) {
                  AsyncValue(:final value?) when value.isEmpty => [
                    EmptyState(icon: Icons.timeline, title: l.noStageLogs),
                  ],
                  AsyncValue(:final value?) => [
                    for (final s in value)
                      Card(
                        child: ListTile(
                          key: Key('stage-${s.id}'),
                          leading: const Icon(Icons.timeline),
                          title: Text(stages[s.json['stage']] ?? l.growthStage),
                          subtitle: Text(
                            [
                              '${s.json['date'] ?? ''}',
                              if (s.json['condition'] != null) '${l.condition}: ${s.json['condition']}',
                              if (s.pending) l.waitingToSync,
                            ].join(' · '),
                          ),
                        ),
                      ),
                  ],
                  AsyncError(:final error) => [Text(ApiException.from(error).message)],
                  _ => [const LinearProgressIndicator()],
                },
              ],
            ),
          ),
          AsyncError(:final error) => EmptyState(
            icon: Icons.cloud_off_outlined,
            title: ApiException.from(error).message,
          ),
          _ => const Center(child: CircularProgressIndicator()),
        },
      ),
    );
  }
}

/// Logs a growth stage on a batch: offline-safe (Outbox, client id).
Future<void> showStageLogDialog(BuildContext context, WidgetRef ref, String batchId) async {
  final l = AppLocalizations.of(context);
  String? stage;
  var date = DateTime.now();
  double condition = 3;
  final notes = TextEditingController();
  final ok = await showDialog<bool>(
    context: context,
    builder: (dc) => StatefulBuilder(
      builder: (dc, set) => AlertDialog(
        title: Text(l.logStage),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            LookupDropdown(
              key: const Key('stage-stage'),
              list: 'growth_stage',
              label: l.growthStage,
              value: stage,
              onChanged: (v) => set(() => stage = v),
            ),
            DateTile(label: l.date, value: date, onPick: (d) => set(() => date = d)),
            Text('${l.condition}: ${condition.round()}'),
            Slider(value: condition, min: 0, max: 4, divisions: 4, onChanged: (v) => set(() => condition = v)),
            TextField(
              controller: notes,
              decoration: InputDecoration(labelText: l.notesNoNames),
            ),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(dc, false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('stage-save'),
            onPressed: stage == null ? null : () => Navigator.pop(dc, true),
            child: Text(l.save),
          ),
        ],
      ),
    ),
  );
  final text = notes.text.trim();
  notes.dispose();
  if (ok != true || stage == null || !context.mounted) return;
  try {
    final r = await ref.read(workRepositoryProvider).record('stage_logs', {
      'batch_id': batchId,
      'stage': stage,
      'date': ymd(date),
      'condition': condition.round(),
      if (text.isNotEmpty) 'notes': text,
    });
    if (context.mounted) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(r.pending ? l.savedOffline : l.saved)));
    }
  } catch (e) {
    if (context.mounted) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    }
  }
  ref.invalidate(stageLogsProvider(batchId));
}

/// Create or edit a crop batch (online).
class BatchForm extends ConsumerStatefulWidget {
  const BatchForm({super.key, this.row});
  final WorkRow? row;
  @override
  ConsumerState<BatchForm> createState() => _BatchFormState();
}

class _BatchFormState extends ConsumerState<BatchForm> {
  late final Map<String, dynamic> _j = {...?widget.row?.json};
  late final _name = TextEditingController(text: _j['name'] as String? ?? '');
  late final _notes = TextEditingController(text: _j['notes'] as String? ?? '');
  late final _expected = TextEditingController(
    text: _j['expected_yield_kg'] == null ? '' : '${_j['expected_yield_kg']}',
  );
  bool _saving = false;
  // Fodder crops (M12-B4): the stock item the harvest goes into; offered when the livestock module is on.
  late final Future<List<(String, String)>> _items = ref
      .read(entityApiProvider)
      .options('/v1/items?sort=name&limit=200', (x) => '${x['name']} (${x['unit'] ?? ''})');

  DateTime? _date(String k) => DateTime.tryParse(_j[k] as String? ?? '');

  @override
  void dispose() {
    _name.dispose();
    _notes.dispose();
    _expected.dispose();
    super.dispose();
  }

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    if (_j['crop_id'] == null || (widget.row == null && _j['farm_id'] == null)) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.chooseFarmAndCrop)));
      return;
    }
    setState(() => _saving = true);
    final body = <String, dynamic>{
      if (widget.row == null) 'farm_id': _j['farm_id'],
      'name': _name.text.trim(),
      'crop_id': _j['crop_id'],
      'variety_id': _j['variety_id'],
      'season': _j['season'],
      'year': _j['year'] ?? DateTime.now().year,
      'start_date': ?_j['start_date'],
      'expected_harvest': _j['expected_harvest'],
      'status': _j['status'] ?? 'active',
      'expected_yield_kg': num.tryParse(_expected.text.trim().replaceAll(',', '.')),
      if (ref.read(canProvider('livestock.view'))) 'fodder_item_id': _j['fodder_item_id'],
      'notes': _notes.text.trim(),
    };
    final repo = ref.read(workRepositoryProvider);
    try {
      final saved = widget.row == null
          ? await repo.create('crop_batches', body)
          : await repo.patch('crop_batches', widget.row!, body);
      ref.invalidate(workListProvider('crop_batches'));
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(saved.queued ? l.savedOffline : l.saved)));
      if (widget.row == null) {
        context.pushReplacement('/work/batch/${saved.id}');
      } else {
        Navigator.pop(context, true);
      }
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final farms = farmNames();
    final year = DateTime.now().year;
    return Scaffold(
      appBar: AppBar(
        title: Text(widget.row == null ? l.newBatch : l.editBatch),
        actions: [TextButton(key: const Key('batch-save'), onPressed: _saving ? null : _save, child: Text(l.save))],
      ),
      body: ContentWidth(
        child: ListView(
          key: const Key('batch-form'),
          padding: const EdgeInsets.all(Tokens.md),
          children: [
            if (widget.row == null)
              DropdownButtonFormField<String>(
                key: const Key('batch-farm'),
                isExpanded: true,
                initialValue: _j['farm_id'] as String?,
                decoration: InputDecoration(labelText: l.farm, helperText: farms.isEmpty ? l.choosePlace : null),
                items: [
                  for (final e in farms.entries)
                    DropdownMenuItem(
                      value: e.key,
                      child: Text(e.value, overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => setState(() => _j['farm_id'] = v),
              ),
            TextField(
              key: const Key('batch-name'),
              controller: _name,
              decoration: InputDecoration(labelText: l.name),
            ),
            CatalogDropdown(
              key: const Key('batch-crop'),
              kind: 'crop',
              label: l.crop,
              value: _j['crop_id'] as String?,
              onChanged: (v) => setState(() => _j['crop_id'] = v),
            ),
            CatalogDropdown(
              key: const Key('batch-variety'),
              kind: 'variety',
              label: l.variety,
              value: _j['variety_id'] as String?,
              onChanged: (v) => setState(() => _j['variety_id'] = v),
            ),
            LookupDropdown(
              key: const Key('batch-season'),
              list: 'season',
              label: l.season,
              value: _j['season'] as String?,
              onChanged: (v) => setState(() => _j['season'] = v),
            ),
            DropdownButtonFormField<int>(
              key: const Key('batch-year'),
              isExpanded: true,
              initialValue: (_j['year'] as num?)?.toInt() ?? year,
              decoration: InputDecoration(labelText: l.year),
              items: [for (var y = year + 1; y >= year - 5; y--) DropdownMenuItem(value: y, child: Text('$y'))],
              onChanged: (v) => setState(() => _j['year'] = v),
            ),
            DropdownButtonFormField<String>(
              key: const Key('batch-status'),
              isExpanded: true,
              initialValue: _j['status'] as String? ?? 'active',
              decoration: InputDecoration(labelText: l.statusLabel),
              items: [for (final s in batchStatuses) DropdownMenuItem(value: s, child: Text(batchStatusLabel(l, s)))],
              onChanged: (v) => setState(() => _j['status'] = v),
            ),
            DateTile(
              label: l.startDate,
              value: _date('start_date'),
              onPick: (d) => setState(() => _j['start_date'] = ymd(d)),
            ),
            DateTile(
              label: l.expectedHarvest,
              value: _date('expected_harvest'),
              onPick: (d) => setState(() => _j['expected_harvest'] = ymd(d)),
              onClear: () => setState(() => _j['expected_harvest'] = null),
            ),
            TextField(
              controller: _expected,
              keyboardType: const TextInputType.numberWithOptions(decimal: true),
              decoration: InputDecoration(labelText: l.expectedYieldKg),
            ),
            if (ref.watch(canProvider('livestock.view')))
              FutureBuilder<List<(String, String)>>(
                future: _items,
                builder: (c, snap) {
                  final items = snap.data ?? const [];
                  final v = _j['fodder_item_id'] as String?;
                  return DropdownButtonFormField<String?>(
                    key: const Key('batch-fodder-item'),
                    isExpanded: true,
                    initialValue: items.any((e) => e.$1 == v) ? v : null,
                    decoration: InputDecoration(labelText: l.fodderItem, helperText: l.fodderItemHelp, helperMaxLines: 3),
                    items: [
                      DropdownMenuItem<String?>(value: null, child: Text(l.none)),
                      for (final e in items)
                        DropdownMenuItem<String?>(value: e.$1, child: Text(e.$2, overflow: TextOverflow.ellipsis)),
                    ],
                    onChanged: (x) => setState(() => _j['fodder_item_id'] = x),
                  );
                },
              ),
            TextField(
              controller: _notes,
              maxLines: 3,
              decoration: InputDecoration(labelText: l.notesNoNames),
            ),
          ],
        ),
      ),
    );
  }
}
