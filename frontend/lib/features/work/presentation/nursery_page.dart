import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';
import 'package:uuid/uuid.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/format/org_format.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/storage/local_cache.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth, EmptyState, showError, showSavedOffline;
import '../../../shared/widgets/record_form.dart';
import 'batch_page.dart' show farmNames;
import 'work_fields.dart' show catalogListProvider;

/// Nursery batches (backend internal/money/nursery.go, M13-B5): seed sown in trays, then germination, culling,
/// ready counts, transplanting into a crop batch or selling as seedlings, inputs from stock and other costs — each a
/// log entry written through the Outbox (client id), so the nursery hand can record offline.

typedef Json = Map<String, dynamic>;

const nurseryLogKinds = ['germinated', 'culled', 'ready', 'transplanted', 'sold', 'input', 'cost', 'stage'];

String nurseryKindLabel(AppLocalizations l, String k) => switch (k) {
  'germinated' => l.nursery_germinated,
  'culled' => l.nursery_culled,
  'ready' => l.nursery_ready,
  'transplanted' => l.nursery_transplanted,
  'sold' => l.nursery_sold,
  'input' => l.nursery_input,
  'cost' => l.nursery_cost,
  _ => l.nursery_stage,
};

IconData nurseryKindIcon(String k) => switch (k) {
  'germinated' => Icons.spa_outlined,
  'culled' => Icons.content_cut,
  'ready' => Icons.check_circle_outline,
  'transplanted' => Icons.move_down,
  'sold' => Icons.sell_outlined,
  'input' => Icons.inventory_2_outlined,
  'cost' => Icons.payments_outlined,
  _ => Icons.timeline,
};

/// Money with [decimals] in the org's currency.
String nurseryMoney(WidgetRef ref, BuildContext context, num v, {int decimals = 0}) {
  final f = ref.watch(orgFormatProvider).value;
  final lang = Localizations.localeOf(context).languageCode;
  return f == null ? v.toStringAsFixed(decimals) : f.money(v, uiLocale: lang, decimals: decimals);
}

String _num(Object? v) {
  if (v is! num) return '—';
  return v == v.roundToDouble() ? v.toInt().toString() : v.toStringAsFixed(2);
}

/// One nursery batch, last copy kept for offline reading.
final nurseryBatchProvider = FutureProvider.autoDispose.family<Json, String>((ref, id) async {
  final key = 'row:/v1/nursery-batches/$id';
  try {
    final d = await ref.read(entityApiProvider).get('/v1/nursery-batches/$id');
    await LocalCache.putJson(key, d);
    return d;
  } catch (e) {
    final cached = LocalCache.getJson<Json>(key);
    if (cached == null || !ApiException.from(e).isOffline) rethrow;
    return cached;
  }
});

Future<FieldOptions> _catalog(WidgetRef ref, String kind) async => [
  for (final v in await ref.read(catalogListProvider(kind).future)) ('${v['id']}', '${v['name'] ?? ''}'),
];

/// Create form; returns the new batch id (null when cancelled or queued offline).
Future<String?> newNurseryBatch(BuildContext context, WidgetRef ref) async {
  final l = AppLocalizations.of(context);
  final api = ref.read(entityApiProvider);
  final farms = farmNames();
  final body = await showRecordForm(
    context,
    title: l.nursery_new,
    keyPrefix: 'nursery',
    creating: true,
    initial: {'sown_on': ymd(DateTime.now()), if (farms.length == 1) 'farm_id': farms.keys.first},
    fields: [
      FieldSpec(
        'farm_id',
        l.nursery_farm,
        FieldKind.choice,
        required: true,
        options: [for (final e in farms.entries) (e.key, e.value)],
      ),
      FieldSpec('crop_id', l.nursery_crop, FieldKind.choice, required: true, load: () => _catalog(ref, 'crop')),
      FieldSpec('variety_id', l.nursery_variety, FieldKind.choice, load: () => _catalog(ref, 'variety')),
      FieldSpec(
        'feature_id',
        l.nursery_place,
        FieldKind.ref,
        load: () => api.options('/v1/features', (x) => '${x['name'] ?? ''}'),
      ),
      FieldSpec('sown_on', l.nursery_sownOn, FieldKind.date, required: true),
      FieldSpec('trays', l.nursery_trays, FieldKind.integer, min: 0),
      FieldSpec('cells_per_tray', l.nursery_cells, FieldKind.integer, min: 1),
      FieldSpec('sown', l.nursery_sown, FieldKind.integer, min: 1, helper: l.nursery_sownHelp),
      FieldSpec(
        'seed_item_id',
        l.nursery_seedItem,
        FieldKind.ref,
        load: () => api.options('/v1/items', (x) => '${x['name'] ?? ''}'),
      ),
      FieldSpec('seed_qty', l.nursery_seedQty, FieldKind.number, min: 0),
      FieldSpec('seed_unit', l.nursery_unit, FieldKind.text),
      FieldSpec('notes', l.notesLabel, FieldKind.multiline),
    ],
  );
  if (body == null || !context.mounted) return null;
  try {
    final id = const Uuid().v7();
    final res = await api.send('POST', '/v1/nursery-batches', {'id': id, ...body});
    if (res == null) {
      if (context.mounted) showSavedOffline(context);
      return null;
    }
    return id;
  } catch (e) {
    if (context.mounted) showError(context, ApiException.from(e).message);
    return null;
  }
}

/// Nursery batch page: counts and rates, cost, the log, "Record" and close/reopen.
class NurseryPage extends ConsumerWidget {
  const NurseryPage({super.key, required this.batchId});
  final String batchId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(nurseryBatchProvider(batchId));
    final b = async.value;
    final canEdit = ref.watch(canProvider('crops.edit'));
    final closed = b?['status'] == 'closed';
    return Scaffold(
      appBar: AppBar(
        title: Text(
          b == null ? l.nursery_batch : '${b['code']} · ${b['crop_name'] ?? ''}',
          overflow: TextOverflow.ellipsis,
        ),
        actions: [
          if (b != null && canEdit)
            IconButton(
              key: const Key('nursery-status'),
              tooltip: closed ? l.nursery_reopen : l.nursery_close,
              icon: Icon(closed ? Icons.lock_open_outlined : Icons.lock_outline),
              onPressed: () => _setStatus(context, ref, b, closed ? 'active' : 'closed'),
            ),
        ],
      ),
      floatingActionButton: b == null || !canEdit || closed
          ? null
          : FloatingActionButton.extended(
              heroTag: null,
              key: const Key('nursery-record'),
              onPressed: () => _record(context, ref, b),
              icon: const Icon(Icons.add),
              label: Text(l.nursery_record),
            ),
      body: ContentWidth(
        child: switch (async) {
          AsyncValue(value: != null) => RefreshIndicator(
            onRefresh: () => ref.refresh(nurseryBatchProvider(batchId).future),
            child: ListView(
              key: const Key('nursery-detail'),
              padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, 96),
              children: [
                _Summary(b: b!),
                const SizedBox(height: Tokens.md),
                ..._logs(context, ref, b, canEdit),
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

  List<Widget> _logs(BuildContext context, WidgetRef ref, Json b, bool canEdit) {
    final l = AppLocalizations.of(context);
    final logs = ((b['logs'] as List?) ?? const [])
        .cast<Map<dynamic, dynamic>>()
        .map((x) => x.cast<String, dynamic>())
        .toList();
    if (logs.isEmpty) return [EmptyState(icon: Icons.spa_outlined, title: l.nursery_noLogs)];
    return [
      for (final x in logs.reversed)
        Card(
          child: ListTile(
            key: Key('nursery-log-${x['kind']}-${x['id']}'),
            leading: Icon(nurseryKindIcon('${x['kind']}')),
            title: Text(
              [
                nurseryKindLabel(l, '${x['kind']}'),
                if (x['qty'] != null) _num(x['qty']),
                if (x['item_name'] != null) '${x['item_name']} ${_num(x['item_qty'])}',
                if ('${x['stage'] ?? ''}'.isNotEmpty) '${x['stage']}',
              ].join(' · '),
              overflow: TextOverflow.ellipsis,
            ),
            subtitle: Text(
              [
                '${x['date'] ?? ''}',
                if (x['crop_batch_name'] != null) '${x['crop_batch_name']}',
                if (x['lot_code'] != null) l.nursery_lot('${x['lot_code']}'),
                if (x['amount'] is num) nurseryMoney(ref, context, x['amount'] as num),
                if ('${x['notes'] ?? ''}'.isNotEmpty) '${x['notes']}',
              ].join(' · '),
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
            ),
            trailing: !canEdit
                ? null
                : IconButton(
                    key: Key('nursery-undo-${x['id']}'),
                    tooltip: l.nursery_undo,
                    icon: const Icon(Icons.delete_outline),
                    onPressed: () => _undo(context, ref, '${x['id']}'),
                  ),
          ),
        ),
    ];
  }

  Future<void> _setStatus(BuildContext context, WidgetRef ref, Json b, String status) async {
    try {
      await ref.read(entityApiProvider).patch('/v1/nursery-batches/$batchId', b['version'] as int, {'status': status});
      ref.invalidate(nurseryBatchProvider(batchId));
    } catch (e) {
      if (context.mounted) showError(context, ApiException.from(e).message);
    }
  }

  Future<void> _undo(BuildContext context, WidgetRef ref, String logId) async {
    final l = AppLocalizations.of(context);
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => AlertDialog(
        content: Text(l.nursery_undoConfirm),
        actions: [
          TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('nursery-undo-yes'),
            onPressed: () => Navigator.of(dc).pop(true),
            child: Text(l.nursery_undo),
          ),
        ],
      ),
    );
    if (ok != true || !context.mounted) return;
    try {
      await ref.read(entityApiProvider).delete('/v1/nursery-batches/$batchId/logs/$logId');
      ref.invalidate(nurseryBatchProvider(batchId));
    } catch (e) {
      if (context.mounted) showError(context, ApiException.from(e).message);
    }
  }

  Future<void> _record(BuildContext context, WidgetRef ref, Json b) async {
    final l = AppLocalizations.of(context);
    final seeMoney = ref.read(seeMoneyProvider);
    final kind = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (sc) => SafeArea(
        child: ListView(
          shrinkWrap: true,
          children: [
            for (final k in nurseryLogKinds)
              if (k != 'cost' || seeMoney)
                ListTile(
                  key: Key('nursery-kind-$k'),
                  leading: Icon(nurseryKindIcon(k)),
                  title: Text(nurseryKindLabel(l, k)),
                  onTap: () => Navigator.of(sc).pop(k),
                ),
          ],
        ),
      ),
    );
    if (kind == null || !context.mounted) return;
    final api = ref.read(entityApiProvider);
    final qty = FieldSpec('qty', l.nursery_plants, FieldKind.integer, required: true, min: 0);
    final body = await showRecordForm(
      context,
      title: nurseryKindLabel(l, kind),
      keyPrefix: 'nlog',
      creating: true,
      initial: {'date': ymd(DateTime.now())},
      fields: [
        FieldSpec('date', l.nursery_date, FieldKind.date, required: true),
        ...switch (kind) {
          'germinated' || 'culled' || 'ready' => [qty],
          'transplanted' => [
            qty,
            FieldSpec(
              'crop_batch_id',
              l.nursery_cropBatch,
              FieldKind.ref,
              required: true,
              load: () => api.options('/v1/crop-batches?filter[crop_id]=${b['crop_id']}', (x) => '${x['name'] ?? ''}'),
            ),
          ],
          'sold' => [
            qty,
            FieldSpec(
              'store_id',
              l.nursery_store,
              FieldKind.ref,
              load: () => api.options('/v1/features', (x) => '${x['name'] ?? ''}'),
            ),
          ],
          'input' => [
            FieldSpec(
              'item_id',
              l.nursery_item,
              FieldKind.ref,
              required: true,
              load: () => api.options('/v1/items', (x) => '${x['name'] ?? ''}'),
            ),
            FieldSpec('item_qty', l.nursery_itemQty, FieldKind.number, required: true, min: 0),
            FieldSpec('unit', l.nursery_unit, FieldKind.text),
          ],
          'cost' => [FieldSpec('amount', l.nursery_amount, FieldKind.number, required: true, min: 0)],
          _ => [FieldSpec('stage', l.nursery_stageName, FieldKind.text, required: true)],
        },
        FieldSpec('notes', l.notesLabel, FieldKind.multiline),
      ],
    );
    if (body == null || !context.mounted) return;
    try {
      final res = await api.send('POST', '/v1/nursery-batches/$batchId/logs', {
        'id': const Uuid().v7(),
        'kind': kind,
        'device_time': DateTime.now().toUtc().toIso8601String(),
        ...body,
      });
      if (res == null && context.mounted) showSavedOffline(context);
      ref.invalidate(nurseryBatchProvider(batchId));
    } catch (e) {
      if (context.mounted) showError(context, ApiException.from(e).message);
    }
  }
}

class _Summary extends ConsumerWidget {
  const _Summary({required this.b});
  final Json b;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final t = Theme.of(context).textTheme;
    Widget stat(String key, String label, Object? v) => SizedBox(
      width: 120,
      child: Column(
        key: Key('nursery-stat-$key'),
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(_num(v), style: t.titleLarge),
          Text(label, style: t.labelMedium, maxLines: 2, overflow: TextOverflow.ellipsis),
        ],
      ),
    );
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(Tokens.md),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Text(
              [
                b['status'] == 'closed' ? l.nursery_closed : l.nursery_active,
                if (b['variety_name'] != null) '${b['variety_name']}',
                '${b['farm_name'] ?? ''}${b['feature_name'] == null ? '' : ' · ${b['feature_name']}'}',
                '${l.nursery_sownOn} ${b['sown_on'] ?? ''}',
              ].join(' · '),
              style: t.bodyMedium,
            ),
            const SizedBox(height: Tokens.sm),
            Wrap(
              spacing: Tokens.md,
              runSpacing: Tokens.sm,
              children: [
                stat('sown', l.nursery_sown, b['sown']),
                stat('germinated', l.nursery_germinated, b['germinated']),
                stat('culled', l.nursery_culled, b['culled']),
                stat('ready', l.nursery_ready, b['ready']),
                stat('transplanted', l.nursery_transplanted, b['transplanted']),
                stat('sold', l.nursery_sold, b['sold']),
                stat('alive', l.nursery_alive, b['alive']),
              ],
            ),
            const SizedBox(height: Tokens.sm),
            Wrap(
              spacing: Tokens.md,
              runSpacing: Tokens.xs,
              children: [
                if (b['germination_pct'] is num)
                  Text(l.nursery_germinationPct(_num(b['germination_pct'])), key: const Key('nursery-germination')),
                if (b['survival_pct'] is num)
                  Text(l.nursery_survivalPct(_num(b['survival_pct'])), key: const Key('nursery-survival')),
                if (b['cost'] is num) Text(l.nursery_totalCost(nurseryMoney(ref, context, b['cost'] as num))),
                if (b['cost_per_seedling'] is num)
                  Text(
                    l.nursery_costPerSeedling(nurseryMoney(ref, context, b['cost_per_seedling'] as num, decimals: 2)),
                    key: const Key('nursery-unit-cost'),
                  ),
              ],
            ),
          ],
        ),
      ),
    );
  }
}
