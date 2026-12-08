import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';
import '../../work/data/work_repository.dart';
import 'livestock_numbers.dart';
import 'livestock_specs.dart';

/// Feed, rations and grazing (M12-B4, RULES §16). Feed given is a done activity on the group with input lines (issued
/// from stock at FIFO cost); a ration is a daily schedule whose lines (per head or for the group) become each day's
/// task inputs; grazing moves put the group on a pasture or field (the last one is left the same day). Writes go
/// through the Outbox, so all of it works in the shed without signal.

/// Feed metrics of a group (last 30 days).
final groupFeedProvider = FutureProvider.autoDispose.family<Map<String, dynamic>, String>(
  (ref, id) => ref.read(workRepositoryProvider).groupFeed(id),
);

/// Pastures with who is on them and their rest days.
final pasturesProvider = FutureProvider.autoDispose<Map<String, dynamic>>(
  (ref) => ref.read(workRepositoryProvider).pastures(),
);

/// Up to this many feed lines per form.
const feedLines = 3;

String _num(num v) => v == v.roundToDouble() ? v.toInt().toString() : v.toStringAsFixed(2);

/// The group's Feed tab: actions, feed cost, rations, grazing and the feed given.
class FeedTab extends ConsumerWidget {
  const FeedTab({super.key, required this.group});
  final WorkRow group;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final canCreate = ref.watch(canProvider('livestock.create'));
    final canTask = ref.watch(canProvider('activities.create'));
    final forms = FeedForms(ref, context);
    final t = Theme.of(context);
    Widget head(String s) => Padding(
      padding: const EdgeInsets.fromLTRB(0, Tokens.md, 0, Tokens.xs),
      child: Text(s, style: t.textTheme.titleMedium),
    );
    return ContentWidth(
      child: RefreshIndicator(
        onRefresh: () async => forms.refresh(),
        child: ListView(
          key: const Key('group-feed-list'),
          padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, 96),
          children: [
            Wrap(
              spacing: Tokens.sm,
              runSpacing: Tokens.sm,
              children: [
                if (canTask)
                  FilledButton.icon(
                    key: const Key('group-feed'),
                    onPressed: () => forms.feed(group.id),
                    icon: const Icon(Icons.grass_outlined),
                    label: Text(l.feedGive),
                  ),
                if (canTask)
                  OutlinedButton.icon(
                    key: const Key('group-ration'),
                    onPressed: () => forms.ration(group.id),
                    icon: const Icon(Icons.event_repeat_outlined),
                    label: Text(l.rationAdd),
                  ),
                if (canCreate)
                  OutlinedButton.icon(
                    key: const Key('group-graze'),
                    onPressed: () => forms.graze(group),
                    icon: const Icon(Icons.landscape_outlined),
                    label: Text(l.grazeMove),
                  ),
              ],
            ),
            const SizedBox(height: Tokens.sm),
            FeedCostCard(groupId: group.id, eggs: group.kind == 'flock'),
            HerdNumbersCard(groupId: group.id, flock: group.kind == 'flock'),
            head(l.grazingTitle),
            _Children(
              table: 'grazing_moves',
              filter: 'group_id',
              id: group.id,
              sort: '-in_on',
              empty: l.grazingNone,
              item: (r) => ListTile(
                key: Key('graze-${r.id}'),
                contentPadding: EdgeInsets.zero,
                leading: const Icon(Icons.landscape_outlined),
                title: Text('${r.json['place_name'] ?? ''}', maxLines: 2, overflow: TextOverflow.ellipsis),
                subtitle: Text(
                  [
                    r.json['out_on'] == null
                        ? l.grazingSince('${r.json['in_on']}')
                        : '${r.json['in_on']} – ${r.json['out_on']}',
                    if (r.json['head_count'] != null) l.headCountValue((r.json['head_count'] as num).toInt()),
                    if (r.pending) l.waitingToSync,
                  ].join(' · '),
                ),
                trailing: r.json['out_on'] == null && canCreate && !r.pending
                    ? IconButton(
                        key: Key('graze-out-${r.id}'),
                        tooltip: l.grazeTakeOut,
                        icon: const Icon(Icons.logout),
                        onPressed: () => forms.takeOut(r),
                      )
                    : null,
                onTap: canCreate && !r.pending ? () => forms.editGraze(r) : null,
              ),
            ),
            head(l.rationsTitle),
            _Children(
              table: 'schedules',
              filter: 'animal_group_id',
              id: group.id,
              sort: 'title',
              empty: l.rationsNone,
              item: (r) => ListTile(
                key: Key('ration-${r.id}'),
                contentPadding: EdgeInsets.zero,
                leading: Icon(r.json['active'] == false ? Icons.pause_circle_outline : Icons.event_repeat_outlined),
                title: Text(r.title, maxLines: 2, overflow: TextOverflow.ellipsis),
                subtitle: Text(
                  [
                    for (final x in (r.json['ration'] as List? ?? const []).cast<Map<String, dynamic>>())
                      '${_num(x['qty'] as num)}${x['unit'] == null ? '' : ' ${x['unit']}'}'
                          '${x['per_head'] == true ? ' ${l.perHead}' : ''}',
                    if (r.json['active'] == false) l.rationPaused,
                  ].join(' · '),
                  maxLines: 2,
                  overflow: TextOverflow.ellipsis,
                ),
                onTap: canTask && !r.pending ? () => forms.editRation(r) : null,
              ),
            ),
            head(l.feedGivenTitle),
            _Children(
              table: 'activities',
              filter: 'animal_group_id',
              id: group.id,
              sort: '-created_at',
              empty: l.feedNone,
              item: (r) => ListTile(
                key: Key('fed-${r.id}'),
                contentPadding: EdgeInsets.zero,
                leading: Icon(r.status == 'done' ? Icons.check_circle_outline : Icons.radio_button_unchecked),
                title: Text(r.title.isEmpty ? l.feedGive : r.title, maxLines: 2, overflow: TextOverflow.ellipsis),
                subtitle: Text(
                  [
                    '${r.json['done_at'] ?? r.json['due_at'] ?? ''}'.split('T').first,
                    if (r.pending) l.waitingToSync,
                  ].join(' · '),
                ),
                onTap: r.pending ? null : () => context.push('/work/task/${r.id}'),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _Children extends ConsumerWidget {
  const _Children({
    required this.table,
    required this.filter,
    required this.id,
    required this.sort,
    required this.empty,
    required this.item,
  });
  final String table, filter, id, sort, empty;
  final Widget Function(WorkRow) item;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final async = ref.watch(livestockChildrenProvider((table, filter, id, sort)));
    return async.when(
      loading: () => const LinearProgressIndicator(),
      error: (e, _) => Text(ApiException.from(e).message),
      data: (rows) => rows.isEmpty
          ? Padding(
              padding: const EdgeInsets.symmetric(vertical: Tokens.sm),
              child: Text(empty),
            )
          : Column(children: [for (final r in rows) item(r)]),
    );
  }
}

/// Feed cost per litre (herds) or per dozen eggs (flocks) of the last 30 days, with what is missing.
class FeedCostCard extends ConsumerWidget {
  const FeedCostCard({super.key, required this.groupId, this.eggs = false});
  final String groupId;
  final bool eggs;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final t = Theme.of(context);
    final async = ref.watch(groupFeedProvider(groupId));
    return Card(
      key: const Key('feed-cost-card'),
      child: Padding(
        padding: const EdgeInsets.all(Tokens.md),
        child: async.when(
          loading: () => const LinearProgressIndicator(),
          error: (e, _) => Text(ApiException.from(e).message),
          data: (d) {
            final ms = {
              for (final m in (d['metrics'] as List? ?? const []).cast<Map<String, dynamic>>()) '${m['key']}': m.cast<String, dynamic>(),
            };
            final shown = <(String, String, String)>[
              ('feed_cost', l.feedCost, ''),
              if (eggs) ('egg_dozens', l.eggDozens, '') else ('milk_l', l.milkLitres, 'l'),
              if (eggs)
                ('feed_cost_per_dozen', l.feedCostPerDozen, '')
              else
                ('feed_cost_per_litre', l.feedCostPerLitre, ''),
            ].where((s) => ms.containsKey(s.$1)).toList();
            final ratio = ms[eggs ? 'feed_cost_per_dozen' : 'feed_cost_per_litre'];
            final reasons = <String>{
              for (final r in (ratio?['missing'] as List? ?? const []).cast<Map<String, dynamic>>()) '${r['label'] ?? r['code']}',
            };
            final comp = (ratio?['completeness'] as num?)?.toDouble();
            return Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                Text(l.feedLast30Days, style: t.textTheme.titleSmall),
                const SizedBox(height: Tokens.sm),
                Wrap(
                  spacing: Tokens.md,
                  runSpacing: Tokens.sm,
                  children: [
                    for (final s in shown)
                      Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Text(s.$2, style: t.textTheme.labelMedium),
                          Text(
                            ms[s.$1]!['value'] == null
                                ? '—'
                                : '${_num(ms[s.$1]!['value'] as num)}${s.$3.isEmpty ? '' : ' ${s.$3}'}',
                            key: Key('metric-${s.$1}'),
                            style: t.textTheme.titleMedium,
                          ),
                        ],
                      ),
                  ],
                ),
                if (ratio?['value'] != null && comp != null && comp < 1)
                  Padding(
                    padding: const EdgeInsets.only(top: Tokens.xs),
                    child: Text(l.partialData((comp * 100).round().toString()), style: t.textTheme.bodySmall),
                  ),
                for (final r in reasons)
                  Padding(
                    padding: const EdgeInsets.only(top: Tokens.xs),
                    child: Row(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      children: [
                        Icon(Icons.info_outline, size: 18, color: t.colorScheme.tertiary),
                        const SizedBox(width: Tokens.xs),
                        Expanded(child: Text(r, style: t.textTheme.bodyMedium)),
                      ],
                    ),
                  ),
              ],
            );
          },
        ),
      ),
    );
  }
}

/// Pastures of the farm(s): who grazes them now, or how long they have rested (longest rest first).
class PastureList extends ConsumerWidget {
  const PastureList({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(pasturesProvider);
    return ContentWidth(
      child: RefreshIndicator(
        onRefresh: () async => ref.invalidate(pasturesProvider),
        child: async.when(
          loading: () => const Center(child: CircularProgressIndicator()),
          error: (e, _) =>
              ErrorState(message: ApiException.from(e).message, onRetry: () => ref.invalidate(pasturesProvider)),
          data: (d) {
            final items = (d['items'] as List? ?? const []).cast<Map<String, dynamic>>();
            if (items.isEmpty) {
              return ListView(
                children: [
                  EmptyState(icon: Icons.landscape_outlined, title: l.pasturesNone, message: l.pasturesNoneBody),
                ],
              );
            }
            return ListView(
              padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.sm, Tokens.md, 96),
              children: [
                for (final p in items)
                  Card(
                    child: ListTile(
                      key: Key('pasture-${p['id']}'),
                      leading: Icon(p['kind'] == 'field' ? Icons.crop_square : Icons.landscape_outlined),
                      title: Text('${p['name']}', maxLines: 2, overflow: TextOverflow.ellipsis),
                      subtitle: Text(
                        [
                          '${p['farm_name'] ?? ''}',
                          if ((p['on_now'] as List? ?? const []).isNotEmpty)
                            l.pastureGrazedBy(
                              (p['on_now'] as List).map((g) => '${(g as Map)['group_name']}').join(', '),
                            )
                          else if (p['rest_days'] != null)
                            l.pastureRestDays((p['rest_days'] as num).toInt())
                          else
                            l.pastureNotGrazed,
                        ].join(' · '),
                        maxLines: 3,
                        overflow: TextOverflow.ellipsis,
                      ),
                      onTap: (p['on_now'] as List? ?? const []).isEmpty
                          ? null
                          : () => context.push('/livestock/group/${((p['on_now'] as List).first as Map)['group_id']}'),
                    ),
                  ),
              ],
            );
          },
        ),
      ),
    );
  }
}

/// Record feed, set up rations, move a group to a pasture.
class FeedForms {
  FeedForms(this.ref, this.context);
  final WidgetRef ref;
  final BuildContext context;

  AppLocalizations get l => AppLocalizations.of(context);
  EntityApi get _api => ref.read(entityApiProvider);
  WorkRepository get _repo => ref.read(workRepositoryProvider);

  void refresh() {
    ref.invalidate(livestockChildrenProvider);
    ref.invalidate(groupFeedProvider);
    ref.invalidate(pasturesProvider);
  }

  void _snack(String text) {
    if (context.mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(text)));
  }

  /// Feed, fodder and mineral items first (others follow: any stock item can be fed).
  Future<FieldOptions> _items() async {
    final rows = await _api.options('/v1/items?sort=name&limit=200', (x) => '${x['name']} (${x['unit'] ?? ''})');
    return rows;
  }

  List<FieldSpec> _lineFields() => [
    for (var i = 1; i <= feedLines; i++) ...[
      FieldSpec('item_$i', l.feedItemN(i), FieldKind.ref, required: i == 1, load: _items),
      FieldSpec('qty_$i', l.quantity, FieldKind.number, required: i == 1, min: 0),
    ],
  ];

  /// The filled lines of a form body as {item_id, qty}.
  static List<Map<String, dynamic>> linesOf(Map<String, dynamic> body) => [
    for (var i = 1; i <= feedLines; i++)
      if (body['item_$i'] != null && body['qty_$i'] is num && (body['qty_$i'] as num) > 0)
        {'item_id': body['item_$i'], 'qty': body['qty_$i']},
  ];

  Future<bool> _send(Future<WorkRow> Function() f) async {
    try {
      final r = await f();
      refresh();
      if (r.pending || r.queued) _snack(l.waitingToSync);
      return true;
    } catch (e) {
      _snack(ApiException.from(e).message);
      return false;
    }
  }

  /// Feed given to the group today (or another day): a done task whose lines are issued from stock.
  Future<bool> feed(String groupId) async {
    final body = await showRecordForm(
      context,
      title: l.feedGive,
      fields: [
        FieldSpec('date', l.date, FieldKind.date, required: true),
        ..._lineFields(),
        FieldSpec('notes', l.notesLabel, FieldKind.multiline),
      ],
      creating: true,
      initial: {'date': ymd(DateTime.now())},
      keyPrefix: 'feed-form',
    );
    if (body == null) return false;
    final lines = linesOf(body);
    if (lines.isEmpty) return false;
    final d = DateTime.parse('${body['date']}T12:00:00');
    return _send(
      () => _repo.record('activities', {
        'animal_group_id': groupId,
        'title': l.feedGive,
        'status': 'done',
        'done_at': d.toUtc().toIso8601String(),
        'inputs': lines,
        if ((body['notes'] as String? ?? '').isNotEmpty) 'notes': body['notes'],
      }),
    );
  }

  /// A daily ration: each day's feeding task carries these lines (per head × the group's animals, or for the group).
  Future<bool> ration(String groupId) async {
    final body = await showRecordForm(
      context,
      title: l.rationAdd,
      fields: [
        FieldSpec('title', l.name, FieldKind.text, required: true),
        FieldSpec('next_run', l.rationStarts, FieldKind.date, required: true),
        ..._lineFields(),
        FieldSpec('per_head', l.perHeadQty, FieldKind.toggle, helper: l.perHeadHelp),
      ],
      creating: true,
      initial: {'title': l.rationDefaultTitle, 'next_run': ymd(DateTime.now()), 'per_head': true},
      keyPrefix: 'ration-form',
    );
    if (body == null) return false;
    final lines = linesOf(body);
    if (lines.isEmpty) return false;
    final perHead = body['per_head'] == true;
    return _send(
      () => _repo.record('schedules', {
        'animal_group_id': groupId,
        'title': body['title'],
        'rrule': {'freq': 'daily'},
        'next_run': body['next_run'],
        'ration': [
          for (final x in lines) {...x, 'per_head': perHead},
        ],
      }),
    );
  }

  /// Rename, pause or delete a ration (tasks already made stay).
  Future<bool> editRation(WorkRow r) async {
    final body = await showRecordForm(
      context,
      title: r.title,
      fields: [
        FieldSpec('title', l.name, FieldKind.text, required: true),
        FieldSpec('active', l.rationActive, FieldKind.toggle),
      ],
      initial: r.json,
      canDelete: true,
      keyPrefix: 'ration-edit',
    );
    if (body == null || body.isEmpty) return false;
    if (body['_delete'] == true) {
      try {
        await _repo.delete('schedules', r.id);
        refresh();
        return true;
      } catch (e) {
        _snack(ApiException.from(e).message);
        return false;
      }
    }
    return _send(() => _repo.patch('schedules', r, body));
  }

  /// Pastures (features of type pasture) and fields of the group's farm, as `feature:<id>` / `field:<id>`.
  Future<FieldOptions> _places(String farmId) async {
    final pastures = await _repo.pastures();
    final fields = await _api.options('/v1/fields?filter[farm_id]=$farmId&sort=name&limit=200', (x) => '${x['name']}');
    return [
      for (final p in (pastures['items'] as List? ?? const []).cast<Map<String, dynamic>>())
        if (p['kind'] == 'feature' && p['farm_id'] == farmId) ('feature:${p['id']}', '${p['name']}'),
      for (final f in fields) ('field:${f.$1}', f.$2),
    ];
  }

  /// Put the group on a pasture or field from a day (it leaves the one it is on that day).
  Future<bool> graze(WorkRow group) async {
    final body = await showRecordForm(
      context,
      title: l.grazeMove,
      fields: [
        FieldSpec(
          'place',
          l.pastureOrField,
          FieldKind.choice,
          required: true,
          load: () => _places('${group.json['farm_id']}'),
        ),
        FieldSpec('in_on', l.grazeFrom, FieldKind.date, required: true),
        FieldSpec('notes', l.notesLabel, FieldKind.multiline),
      ],
      creating: true,
      initial: {'in_on': ymd(DateTime.now())},
      keyPrefix: 'graze-form',
    );
    if (body == null || body['place'] == null) return false;
    final place = '${body['place']}'.split(':');
    return _send(
      () => _repo.record('grazing_moves', {
        'group_id': group.id,
        '${place.first}_id': place.last,
        'in_on': body['in_on'],
        if ((body['notes'] as String? ?? '').isNotEmpty) 'notes': body['notes'],
      }),
    );
  }

  /// Take the group off the pasture today.
  Future<bool> takeOut(WorkRow r) => _send(() => _repo.patch('grazing_moves', r, {'out_on': ymd(DateTime.now())}));

  Future<bool> editGraze(WorkRow r) async {
    final body = await showRecordForm(
      context,
      title: '${r.json['place_name'] ?? l.grazeMove}',
      fields: [
        FieldSpec('in_on', l.grazeFrom, FieldKind.date, required: true),
        FieldSpec('out_on', l.grazeUntil, FieldKind.date),
        FieldSpec('head_count', l.headCount, FieldKind.integer, min: 0),
        FieldSpec('notes', l.notesLabel, FieldKind.multiline),
      ],
      initial: r.json,
      canDelete: true,
      keyPrefix: 'graze-edit',
    );
    if (body == null || body.isEmpty) return false;
    if (body['_delete'] == true) {
      try {
        await _repo.delete('grazing_moves', r.id);
        refresh();
        return true;
      } catch (e) {
        _snack(ApiException.from(e).message);
        return false;
      }
    }
    return _send(() => _repo.patch('grazing_moves', r, body));
  }
}
