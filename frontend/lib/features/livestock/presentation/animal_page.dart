import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';
import '../../work/data/work_repository.dart';
import 'livestock_numbers.dart';
import 'livestock_specs.dart';
import 'production.dart';

/// One animal: its details, actions (record, move, sold/died, edit) and its history (animal_events, newest first).
class AnimalPage extends ConsumerWidget {
  const AnimalPage({super.key, required this.animalId});
  final String animalId;

  void _reload(WidgetRef ref) {
    ref.invalidate(livestockRowProvider(('animals', animalId)));
    ref.invalidate(livestockChildrenProvider);
    ref.invalidate(animalNumbersProvider(animalId));
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(livestockRowProvider(('animals', animalId)));
    final canCreate = ref.watch(canProvider('livestock.create'));
    final canEdit = ref.watch(canProvider('livestock.edit'));
    final canSensor = ref.watch(canProvider('sensors.edit'));
    final forms = LivestockForms(ref, context);
    final r = async.value;
    final live = r != null && !exitStatuses.contains(r.status);
    return Scaffold(
      appBar: AppBar(
        title: Text(r == null ? l.animals : '${r.json['tag']}'),
        actions: [
          if (r != null && canEdit)
            IconButton(
              key: const Key('animal-edit'),
              tooltip: l.edit,
              icon: const Icon(Icons.edit_outlined),
              onPressed: () async {
                if (await forms.edit('animals', r)) {
                  if (!context.mounted) return;
                  _reload(ref);
                }
              },
            ),
        ],
      ),
      floatingActionButton: r != null && live && canCreate
          ? FloatingActionButton.extended(heroTag: null, 
              key: const Key('animal-record'),
              onPressed: () async {
                if (await forms.recordEvent(animalId: r.id)) _reload(ref);
              },
              icon: const Icon(Icons.add),
              label: Text(l.record),
            )
          : null,
      body: async.when(
        loading: () => const Center(child: CircularProgressIndicator()),
        error: (e, _) => ErrorState(message: ApiException.from(e).message, onRetry: () => _reload(ref)),
        data: (r) => ContentWidth(
          child: RefreshIndicator(
            onRefresh: () async => _reload(ref),
            child: ListView(
              key: const Key('animal-list'),
              // room below the last row so the Record button never covers it
              padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, 96),
              children: [
                _Details(row: r),
                if (live && (canCreate || canEdit || canSensor))
                  Padding(
                    padding: const EdgeInsets.symmetric(vertical: Tokens.sm),
                    child: Wrap(
                      spacing: Tokens.sm,
                      runSpacing: Tokens.sm,
                      children: [
                        if (canCreate)
                          OutlinedButton.icon(
                            key: const Key('animal-health'),
                            onPressed: () async {
                              if (await forms.recordHealth(animalId: r.id)) _reload(ref);
                            },
                            icon: const Icon(Icons.vaccines_outlined),
                            label: Text(l.healthAction),
                          ),
                        if (canCreate && r.json['sex'] == 'f')
                          OutlinedButton.icon(
                            key: const Key('animal-breeding'),
                            onPressed: () async {
                              if (await forms.breeding(r)) _reload(ref);
                            },
                            icon: const Icon(Icons.favorite_border),
                            label: Text(l.breedingAction),
                          ),
                        if (canCreate)
                          OutlinedButton.icon(
                            key: const Key('animal-move'),
                            onPressed: () async {
                              if (await forms.move(r)) _reload(ref);
                            },
                            icon: const Icon(Icons.swap_horiz),
                            label: Text(l.moveAnimal),
                          ),
                        if (canCreate)
                          OutlinedButton.icon(
                            key: const Key('animal-production'),
                            onPressed: () async {
                              if (await ProductionForms(ref, context).record(animalId: r.id)) _reload(ref);
                            },
                            icon: const Icon(Icons.water_drop_outlined),
                            label: Text(l.recordProduction),
                          ),
                        if (canSensor)
                          OutlinedButton.icon(
                            key: const Key('animal-sensor'),
                            onPressed: () => attachSensor(context, ref, targetType: 'animal', targetId: r.id),
                            icon: const Icon(Icons.sensors),
                            label: Text(l.attachSensor),
                          ),
                        if (canEdit)
                          OutlinedButton.icon(
                            key: const Key('animal-exit'),
                            onPressed: () async {
                              if (await forms.exit(r)) _reload(ref);
                            },
                            icon: const Icon(Icons.logout),
                            label: Text(l.animalLeft),
                          ),
                      ],
                    ),
                  ),
                AnimalNumbersCard(animalId: r.id, female: r.json['sex'] == 'f'),
                const SizedBox(height: Tokens.sm),
                Text(l.productionTab, style: Theme.of(context).textTheme.titleMedium),
                ProductionList(filter: 'animal_id', id: r.id),
                const SizedBox(height: Tokens.sm),
                Text(l.animalHistory, style: Theme.of(context).textTheme.titleMedium),
                EventTimeline(filter: 'animal_id', id: r.id),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

class _Details extends ConsumerWidget {
  const _Details({required this.row});
  final WorkRow row;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final j = row.json;
    final group = j['group_id'] as String?;
    Widget line(String label, String? value) => value == null || value.isEmpty
        ? const SizedBox.shrink()
        : Padding(padding: const EdgeInsets.symmetric(vertical: 2), child: Text('$label: $value'));
    return Card(
      child: Padding(
        padding: const EdgeInsets.all(Tokens.md),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            if ((j['name'] as String? ?? '').isNotEmpty)
              Text('${j['name']}', style: Theme.of(context).textTheme.titleLarge),
            line(l.statusLabel, animalStatusLabel(l, row.status)),
            if (j['expected_birth_on'] != null) Text(l.expectedBirthOn('${j['expected_birth_on']}')),
            ..._withheld(context, l, j),
            line(l.sex, j['sex'] == 'm' ? l.male : l.female),
            line(l.bornOn, j['born_on'] == null ? null : '${j['born_on']}${j['born_on_est'] == true ? ' (~)' : ''}'),
            if (j['last_weight_kg'] != null) Text(l.lastWeightKg('${j['last_weight_kg']}')),
            line(l.sireText, j['sire_text'] as String?),
            line(l.exitOn, j['exit_on'] as String?),
            line(l.notesLabel, j['notes'] as String?),
            if (group != null)
              Align(
                alignment: AlignmentDirectional.centerStart,
                child: TextButton.icon(
                  key: const Key('animal-group-link'),
                  onPressed: () => context.push('/livestock/group/$group'),
                  icon: const Icon(Icons.groups_outlined),
                  label: Text(l.animalGroup),
                ),
              ),
            if (j['dam_id'] != null)
              Align(
                alignment: AlignmentDirectional.centerStart,
                child: TextButton.icon(
                  onPressed: () => context.push('/livestock/animal/${j['dam_id']}'),
                  icon: const Icon(Icons.female),
                  label: Text(l.dam),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

/// Withheld milk/eggs and meat (RULES §16), shown while the date is today or later.
List<Widget> _withheld(BuildContext context, AppLocalizations l, Map<String, dynamic> j) {
  final today = ymd(DateTime.now());
  final err = Theme.of(context).colorScheme.error;
  return [
    for (final (k, label) in [('milk_withheld', l.milkWithheldUntil), ('meat_withheld', l.meatWithheldUntil)])
      if (j[k] is String && (j[k] as String).compareTo(today) >= 0)
        Padding(
          key: Key('withheld-$k'),
          padding: const EdgeInsets.symmetric(vertical: 2),
          child: Row(
            children: [
              Icon(Icons.warning_amber_rounded, color: err, size: 18),
              const SizedBox(width: Tokens.xs),
              Expanded(
                child: Text(label(j[k] as String), style: TextStyle(color: err, fontWeight: FontWeight.w600)),
              ),
            ],
          ),
        ),
  ];
}

/// Events of one animal or group, newest first (works offline from the last copy).
class EventTimeline extends ConsumerWidget {
  const EventTimeline({super.key, required this.filter, required this.id});
  final String filter, id;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(livestockChildrenProvider(('animal_events', filter, id, '-date')));
    final canEdit = ref.watch(canProvider('livestock.edit'));
    return async.when(
      loading: () => const Padding(padding: EdgeInsets.all(Tokens.md), child: LinearProgressIndicator()),
      error: (e, _) => Text(ApiException.from(e).message),
      data: (rows) => rows.isEmpty
          ? Padding(padding: const EdgeInsets.all(Tokens.md), child: Text(l.noAnimalEvents))
          : Column(
              children: [
                for (final e in rows)
                  ListTile(
                    key: Key('event-${e.id}'),
                    contentPadding: EdgeInsets.zero,
                    leading: Icon(eventIcon(e.kind ?? 'note')),
                    title: Text(eventKindLabel(l, e.kind ?? 'note')),
                    subtitle: Text(_summary(l, e)),
                    // Edit or delete: the server recomputes what the event changed (weight, group, death, count).
                    trailing: canEdit && !e.pending ? const Icon(Icons.edit_outlined, size: 18) : null,
                    onTap: canEdit && !e.pending ? () => LivestockForms(ref, context).editEvent(e) : null,
                  ),
              ],
            ),
    );
  }

  static String _summary(AppLocalizations l, WorkRow e) {
    final m = (e.json['measures'] as Map?) ?? const {};
    return [
      '${e.json['date'] ?? ''}',
      if (m['weight_kg'] != null) '${m['weight_kg']} kg',
      if (m['count'] != null) '${l.countLabel}: ${m['count']}',
      if (e.json['item_name'] != null) '${e.json['item_name']}${e.json['qty'] != null ? ' × ${e.json['qty']}' : ''}',
      if (e.json['withdrawal_milk_until'] != null) l.milkWithheldUntil('${e.json['withdrawal_milk_until']}'),
      if (e.json['withdrawal_meat_until'] != null) l.meatWithheldUntil('${e.json['withdrawal_meat_until']}'),
      if (e.json['next_due_on'] != null) '${l.nextDoseOn}: ${e.json['next_due_on']}',
      if (e.json['expected_on'] != null) l.expectedBirthOn('${e.json['expected_on']}'),
      if ((e.json['result'] as String? ?? '').isNotEmpty) '${e.json['result']}',
      if ((e.json['notes'] as String? ?? '').isNotEmpty) '${e.json['notes']}',
      if (e.pending) l.waitingToSync,
    ].join(' · ');
  }
}
