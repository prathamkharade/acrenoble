import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/storage/local_cache.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth, EmptyState, showError;
import '../../../shared/widgets/record_form.dart';
import '../../work/presentation/nursery_page.dart' show nurseryMoney;
import 'damage_labels.dart';

typedef Json = Map<String, dynamic>;

/// One cached GET (last copy kept for offline reading).
Future<Json> _cachedGet(Ref ref, String path) async {
  final key = 'row:$path';
  try {
    final d = await ref.read(entityApiProvider).get(path);
    await LocalCache.putJson(key, d);
    return d;
  } catch (e) {
    final cached = LocalCache.getJson<Json>(key);
    if (cached == null || !ApiException.from(e).isOffline) rethrow;
    return cached;
  }
}

final incidentProvider = FutureProvider.autoDispose.family<Json, String>(
  (ref, id) => _cachedGet(ref, '/v1/incidents/$id'),
);

/// The incident's impacts, the weather days it covered and the claims citing it (GET /v1/incident-impacts).
final incidentDamageProvider = FutureProvider.autoDispose.family<Json, String>(
  (ref, id) => _cachedGet(ref, '/v1/incident-impacts?incident_id=$id'),
);

/// Incident page (M13-B5 weather damage): the event and its days, the weather recorded then, insurance claims
/// that cite it, and what it hit (area %, qty lost, estimated loss) — added and removed here.
class IncidentPage extends ConsumerWidget {
  const IncidentPage({super.key, required this.incidentId});
  final String incidentId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(incidentProvider(incidentId));
    final dmg = ref.watch(incidentDamageProvider(incidentId)).value;
    final inc = async.value;
    final event = '${inc?['event'] ?? ''}';
    return Scaffold(
      appBar: AppBar(
        title: Text(
          inc == null
              ? l.dmg_incident
              : (event.isEmpty ? incidentKindLabel(l, '${inc['kind']}') : eventLabel(l, event)),
          overflow: TextOverflow.ellipsis,
        ),
        actions: [
          if (inc != null && ref.watch(canProvider('risks.edit')))
            IconButton(
              key: const Key('incident-edit'),
              tooltip: l.dmg_editEvent,
              icon: const Icon(Icons.edit_outlined),
              onPressed: () async {
                final ok = await editEntity(
                  context,
                  ref,
                  base: '/v1/incidents',
                  title: l.dmg_editEvent,
                  row: ApiRow(inc),
                  keyPrefix: 'incident',
                  offline: true,
                  fields: [
                    FieldSpec(
                      'kind',
                      l.whatHappened,
                      FieldKind.choice,
                      required: true,
                      options: [for (final k in incidentKinds) (k, incidentKindLabel(l, k))],
                    ),
                    FieldSpec(
                      'event',
                      l.dmg_event,
                      FieldKind.choice,
                      options: [for (final k in weatherEvents) (k, eventLabel(l, k))],
                    ),
                    FieldSpec('start_on', l.dmg_start, FieldKind.date),
                    FieldSpec('end_on', l.dmg_end, FieldKind.date),
                    FieldSpec(
                      'severity',
                      l.severity,
                      FieldKind.choice,
                      options: [for (final k in incidentSeverities) (k, severityLabel(l, k))],
                    ),
                    FieldSpec('description', l.description, FieldKind.multiline),
                  ],
                );
                if (ok) ref.invalidate(incidentProvider(incidentId));
              },
            ),
        ],
      ),
      floatingActionButton: inc == null || !ref.watch(canProvider('risks.create'))
          ? null
          : FloatingActionButton.extended(
              heroTag: null,
              key: const Key('damage-add'),
              onPressed: () => _addImpact(context, ref),
              icon: const Icon(Icons.add),
              label: Text(l.dmg_add),
            ),
      body: ContentWidth(
        child: switch (async) {
          AsyncValue(value: != null) => RefreshIndicator(
            onRefresh: () async {
              ref.invalidate(incidentDamageProvider(incidentId));
              final _ = await ref.refresh(incidentProvider(incidentId).future);
            },
            child: ListView(
              key: const Key('incident-detail'),
              padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, 96),
              children: [
                Card(
                  child: ListTile(
                    leading: const Icon(Icons.thunderstorm_outlined),
                    title: Text(
                      [incidentKindLabel(l, '${inc!['kind']}'), severityLabel(l, '${inc['severity']}')].join(' · '),
                    ),
                    subtitle: Text(
                      [
                        '${inc['date']}',
                        if (inc['start_on'] != null) '${l.dmg_start} ${inc['start_on']}',
                        if (inc['end_on'] != null) '${l.dmg_end} ${inc['end_on']}',
                        if ('${inc['description'] ?? ''}'.isNotEmpty) '${inc['description']}',
                        if (inc['impact_loss'] is num)
                          l.dmg_total(nurseryMoney(ref, context, inc['impact_loss'] as num)),
                      ].join(' · '),
                    ),
                  ),
                ),
                _section(context, l.dmg_weather),
                ..._weather(l, dmg),
                _section(context, l.dmg_claims),
                ..._claims(l, dmg),
                _section(context, l.dmg_impacts),
                ..._impacts(context, ref, l, dmg),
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

  Widget _section(BuildContext context, String title) => Padding(
    padding: const EdgeInsets.only(top: Tokens.md, bottom: Tokens.sm),
    child: Text(title, style: Theme.of(context).textTheme.titleMedium),
  );

  List<Widget> _weather(AppLocalizations l, Json? dmg) {
    final days = ((dmg?['weather'] as List?) ?? const []).cast<Map<dynamic, dynamic>>();
    if (days.isEmpty) return [Text(l.dmg_noWeather, key: const Key('damage-no-weather'))];
    String n(Object? v) => v is num ? (v == v.roundToDouble() ? '${v.toInt()}' : v.toStringAsFixed(1)) : '–';
    return [
      for (final d in days)
        ListTile(
          key: Key('damage-day-${d['date']}'),
          dense: true,
          leading: const Icon(Icons.wb_cloudy_outlined),
          title: Text('${d['date']}'),
          subtitle: Text('${n(d['tmin'])}–${n(d['tmax'])} °C · ${n(d['rain_mm'])} mm · ${n(d['wind'])} m/s'),
        ),
    ];
  }

  List<Widget> _claims(AppLocalizations l, Json? dmg) {
    final claims = ((dmg?['claims'] as List?) ?? const []).cast<Map<dynamic, dynamic>>();
    if (claims.isEmpty) return [Text(l.dmg_noClaims)];
    return [
      for (final c in claims)
        ListTile(
          key: Key('damage-claim-${c['id']}'),
          dense: true,
          leading: const Icon(Icons.shield_outlined),
          title: Text('${c['title']}'),
          subtitle: Text('${c['status']}'),
        ),
    ];
  }

  List<Widget> _impacts(BuildContext context, WidgetRef ref, AppLocalizations l, Json? dmg) {
    final items = ((dmg?['items'] as List?) ?? const []).cast<Map<dynamic, dynamic>>().map(
      (x) => x.cast<String, dynamic>(),
    );
    if (items.isEmpty) return [EmptyState(icon: Icons.grass_outlined, title: l.dmg_noImpacts)];
    final canDelete = ref.watch(canProvider('risks.delete'));
    return [
      for (final x in items)
        ImpactTile(impact: x, onDelete: canDelete ? () => _delete(context, ref, '${x['id']}') : null),
    ];
  }

  Future<void> _delete(BuildContext context, WidgetRef ref, String id) async {
    final l = AppLocalizations.of(context);
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => AlertDialog(
        content: Text(l.dmg_remove),
        actions: [
          TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('damage-remove-yes'),
            onPressed: () => Navigator.of(dc).pop(true),
            child: Text(l.delete),
          ),
        ],
      ),
    );
    if (ok != true || !context.mounted) return;
    try {
      await ref.read(entityApiProvider).delete('/v1/incident-impacts/$id');
    } catch (e) {
      if (context.mounted) showError(context, ApiException.from(e).message);
    }
    ref.invalidate(incidentDamageProvider(incidentId));
    ref.invalidate(incidentProvider(incidentId));
  }

  Future<void> _addImpact(BuildContext context, WidgetRef ref) async {
    final l = AppLocalizations.of(context);
    final type = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (sc) => SafeArea(
        child: ListView(
          shrinkWrap: true,
          children: [
            for (final k in impactTargets)
              ListTile(
                key: Key('damage-target-$k'),
                title: Text(targetLabel(l, k)),
                onTap: () => Navigator.of(sc).pop(k),
              ),
          ],
        ),
      ),
    );
    if (type == null || !context.mounted) return;
    final api = ref.read(entityApiProvider);
    final path = switch (type) {
      'field' => '/v1/fields',
      'plot' => '/v1/plots',
      'crop_batch' => '/v1/crop-batches',
      'animal_group' => '/v1/animal-groups',
      'asset' => '/v1/assets',
      _ => '/v1/features',
    };
    final body = await showRecordForm(
      context,
      title: targetLabel(l, type),
      keyPrefix: 'damage',
      creating: true,
      initial: const {'unit': 'kg'},
      fields: [
        FieldSpec(
          'target_id',
          targetLabel(l, type),
          FieldKind.ref,
          required: true,
          load: () => api.options(path, (x) => '${x['name'] ?? x['code'] ?? ''}'),
        ),
        FieldSpec('area_pct', l.dmg_areaPct, FieldKind.number, min: 0, max: 100),
        FieldSpec('qty_lost', l.dmg_qtyLost, FieldKind.number, min: 0),
        FieldSpec('unit', l.dmg_unit, FieldKind.choice, options: [for (final u in lossUnits) (u, u)]),
        if (ref.read(seeMoneyProvider))
          FieldSpec('est_loss', l.dmg_estLoss, FieldKind.number, min: 0, helper: l.dmg_estHelp),
        FieldSpec('notes', l.notesLabel, FieldKind.multiline),
      ],
    );
    if (body == null || !context.mounted) return;
    if (body['qty_lost'] == null) body.remove('unit');
    try {
      await api.create('/v1/incident-impacts', {'incident_id': incidentId, 'target_type': type, ...body});
    } catch (e) {
      if (context.mounted) showError(context, ApiException.from(e).message);
    }
    ref.invalidate(incidentDamageProvider(incidentId));
    ref.invalidate(incidentProvider(incidentId));
  }
}
