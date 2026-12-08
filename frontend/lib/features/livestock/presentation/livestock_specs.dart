import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/network/api_exception.dart';
import '../../../core/pagination/paged.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/record_form.dart';
import '../../work/application/work_controllers.dart';
import '../../work/data/work_repository.dart';

/// Livestock (M12, RULES §16): animal_groups, animals and animal_events are rows of the work CRUD
/// (backend internal/work/spec.go), so they reuse [WorkRepository]: creates go through the Outbox with a client
/// id (offline), edits are version-checked, and `/v1/work-sync` keeps a copy for offline reading.

const animalStatuses = ['active', 'dry', 'pregnant', 'sold', 'dead', 'culled', 'missing'];
const exitStatuses = ['sold', 'dead', 'culled'];
const groupKinds = ['herd', 'flock', 'pen', 'batch'];
const eventKinds = [
  'weight',
  'heat',
  'service',
  'pregnancy_check',
  'birth',
  'dry_off',
  'vaccination',
  'deworming',
  'treatment',
  'illness',
  'injury',
  'vet_visit',
  'death',
  'note',
];

/// Event kinds the server records for many animals at once (weights, births and services are one animal at a time).
const bulkEventKinds = [
  'vaccination',
  'deworming',
  'treatment',
  'illness',
  'injury',
  'vet_visit',
  'heat',
  'pregnancy_check',
  'dry_off',
  'note',
];

/// Doses with a medicine / vaccine: withdrawal and next dose (M12-B2).
const healthKinds = ['vaccination', 'deworming', 'treatment'];

/// Animals per "add" request: a larger flock goes in several requests (the server's guard per request is 1,000,000).
const bulkChunk = 100000;

/// The animals of one group still on the farm, page by page by tag (a flock can hold tens of thousands of birds).
class GroupAnimalsController extends PagedNotifier<WorkRow> {
  GroupAnimalsController(this.groupId);
  final String groupId;

  @override
  ListQuery get initialQuery =>
      ListQuery(sort: 'tag', limit: 50, filters: {'group_id': groupId, 'status][in': 'active,dry,pregnant,missing'});

  @override
  Future<PageData<WorkRow>> fetch(ListQuery query, String? cursor) async {
    final page = await ref.read(workRepositoryProvider).list('animals', query, cursor);
    // The first page carries every animal added offline: keep only this group's.
    return PageData(
      [
        for (final r in page.items)
          if (!r.pending || r.json['group_id'] == groupId) r,
      ],
      nextCursor: page.nextCursor,
      hasMore: page.hasMore,
      fromCache: page.fromCache,
    );
  }
}

final groupAnimalsProvider = NotifierProvider.autoDispose.family<GroupAnimalsController, PagedState<WorkRow>, String>(
  GroupAnimalsController.new,
);

/// One animal, group or event (with the offline fallbacks of [WorkRepository.get]).
final livestockRowProvider = FutureProvider.autoDispose.family<WorkRow, (String, String)>(
  (ref, k) => ref.read(workRepositoryProvider).get(k.$1, k.$2),
);

/// Rows under an animal or group (its events, the animals of a group), first 100, cached for offline reading.
final livestockChildrenProvider = FutureProvider.autoDispose.family<List<WorkRow>, (String, String, String, String)>(
  (ref, k) => ref.read(workRepositoryProvider).children(k.$1, {k.$2: k.$3}, sort: k.$4),
);

String animalStatusLabel(AppLocalizations l, String s) => switch (s) {
  'dry' => l.animalDry,
  'pregnant' => l.animalPregnant,
  'sold' => l.animalSold,
  'dead' => l.animalDead,
  'culled' => l.animalCulled,
  'missing' => l.animalMissing,
  _ => l.animalActive,
};

String groupKindLabel(AppLocalizations l, String k) => switch (k) {
  'flock' => l.kindFlock,
  'pen' => l.kindPen,
  'batch' => l.kindBatch,
  _ => l.kindHerd,
};

String eventKindLabel(AppLocalizations l, String k) => switch (k) {
  'weight' => l.evWeight,
  'heat' => l.evHeat,
  'service' => l.evService,
  'pregnancy_check' => l.evPregnancyCheck,
  'birth' => l.evBirth,
  'dry_off' => l.evDryOff,
  'vaccination' => l.evVaccination,
  'deworming' => l.evDeworming,
  'treatment' => l.evTreatment,
  'illness' => l.evIllness,
  'injury' => l.evInjury,
  'vet_visit' => l.evVetVisit,
  'move' => l.evMove,
  'death' => l.evDeath,
  _ => l.evNote,
};

IconData eventIcon(String k) => switch (k) {
  'weight' => Icons.monitor_weight_outlined,
  'vaccination' || 'deworming' || 'treatment' => Icons.vaccines_outlined,
  'illness' || 'injury' || 'vet_visit' => Icons.healing_outlined,
  'move' => Icons.swap_horiz,
  'death' => Icons.remove_circle_outline,
  'birth' => Icons.child_friendly_outlined,
  'heat' || 'service' || 'pregnancy_check' || 'dry_off' => Icons.favorite_border,
  _ => Icons.notes,
};

/// Field specs and the add / edit / record flows shared by the livestock screens.
class LivestockForms {
  LivestockForms(this.ref, this.context);
  final WidgetRef ref;
  final BuildContext context;

  AppLocalizations get l => AppLocalizations.of(context);
  String get _lang => Localizations.localeOf(context).languageCode;
  EntityApi get _api => ref.read(entityApiProvider);
  WorkRepository get _repo => ref.read(workRepositoryProvider);

  Future<FieldOptions> _catalog(String kind) =>
      _api.options('/v1/catalog?filter[kind]=$kind&sort=name', (x) => x['name'] as String? ?? '');
  Future<FieldOptions> _farms() => _api.options('/v1/farms', (x) => x['name'] as String? ?? '');
  Future<FieldOptions> _groups() =>
      _api.options('/v1/animal-groups?filter[open]=true&sort=name', (x) => x['name'] as String? ?? '');

  Future<FieldOptions> _items() =>
      _api.options('/v1/items?sort=name&limit=200', (x) => '${x['name']} (${x['unit'] ?? ''})');
  Future<FieldOptions> _bulls() => _api.options(
    '/v1/animals?filter[sex]=m&filter[status][in]=active,dry&sort=tag',
    (x) => '${x['tag']} ${x['name'] ?? ''}'.trim(),
  );

  /// Medicine, dose, next dose and withdrawal overrides (empty = the medicine's label). Optional on every form
  /// that records a vaccination / deworming / treatment.
  List<FieldSpec> _doseFields() => [
    FieldSpec('item_id', l.medicineOrVaccine, FieldKind.ref, load: _items),
    FieldSpec('qty', l.doseQty, FieldKind.number, min: 0, helper: l.doseQtyHelp),
    FieldSpec('next_due_on', l.nextDoseOn, FieldKind.date),
    FieldSpec(
      'milk_withdrawal_days',
      l.milkWithdrawalDays,
      FieldKind.integer,
      min: 0,
      max: 365,
      helper: l.withdrawalFromLabel,
    ),
    FieldSpec(
      'meat_withdrawal_days',
      l.meatWithdrawalDays,
      FieldKind.integer,
      min: 0,
      max: 365,
      helper: l.withdrawalFromLabel,
    ),
  ];

  /// Moves the withdrawal overrides of a form body into measures (with [extra] measures).
  static Map<String, dynamic> withDose(Map<String, dynamic> body, [Map<String, dynamic> extra = const {}]) {
    final b = {...body};
    final milk = b.remove('milk_withdrawal_days'), meat = b.remove('meat_withdrawal_days');
    final m = {...extra, 'milk_withdrawal_days': ?milk, 'meat_withdrawal_days': ?meat};
    return {...b, if (m.isNotEmpty || b.containsKey('measures')) 'measures': {...?(b['measures'] as Map?), ...m}};
  }

  List<FieldSpec> groupFields() => [
    FieldSpec('name', l.name, FieldKind.text, required: true),
    FieldSpec(
      'kind',
      l.groupKind,
      FieldKind.choice,
      required: true,
      options: [for (final k in groupKinds) (k, groupKindLabel(l, k))],
    ),
    FieldSpec('species_id', l.species, FieldKind.ref, required: true, load: () => _catalog('species')),
    FieldSpec('farm_id', l.farm, FieldKind.ref, required: true, createOnly: true, load: _farms),
    FieldSpec('purpose', l.purpose, FieldKind.choice, load: () => _api.lookups('animal_purpose', _lang)),
    FieldSpec(
      'feature_id',
      l.homeShed,
      FieldKind.ref,
      load: () => _api.options('/v1/features', (x) => x['name'] as String? ?? ''),
    ),
    FieldSpec('head_count', l.headCount, FieldKind.integer, min: 0, helper: l.headCountHelp),
    FieldSpec('started_on', l.groupStartedOn, FieldKind.date),
    FieldSpec('notes', l.notesLabel, FieldKind.multiline),
  ];

  List<FieldSpec> animalFields({required bool creating}) => [
    FieldSpec('tag', l.animalTag, FieldKind.text, required: true),
    FieldSpec('name', l.name, FieldKind.text),
    FieldSpec('species_id', l.species, FieldKind.ref, required: true, load: () => _catalog('species')),
    FieldSpec('breed_id', l.breed, FieldKind.ref, load: () => _catalog('breed')),
    FieldSpec('sex', l.sex, FieldKind.choice, required: true, options: [('f', l.female), ('m', l.male)]),
    FieldSpec('group_id', l.animalGroup, FieldKind.ref, load: _groups, createOnly: true),
    FieldSpec('farm_id', l.farm, FieldKind.ref, createOnly: true, load: _farms),
    FieldSpec('born_on', l.bornOn, FieldKind.date),
    FieldSpec('born_on_est', l.bornOnEstimated, FieldKind.toggle),
    FieldSpec(
      'origin',
      l.origin,
      FieldKind.choice,
      options: [('born', l.originBorn), ('bought', l.originBought), ('gift', l.originGift)],
    ),
    FieldSpec(
      'dam_id',
      l.dam,
      FieldKind.ref,
      load: () => _api.options('/v1/animals?filter[sex]=f&sort=tag', (x) => '${x['tag']} ${x['name'] ?? ''}'.trim()),
    ),
    FieldSpec('sire_text', l.sireText, FieldKind.text),
    if (!creating)
      FieldSpec(
        'status',
        l.statusLabel,
        FieldKind.choice,
        options: [for (final s in animalStatuses) (s, animalStatusLabel(l, s))],
      ),
    FieldSpec('notes', l.notesLabel, FieldKind.multiline),
  ];

  void _error(Object e) {
    if (context.mounted) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    }
  }

  void _saved(WorkRow r) {
    if (context.mounted && r.pending) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.waitingToSync)));
    }
  }

  /// Farm to preselect when the org has exactly one (most do).
  Future<String?> _onlyFarm() async {
    try {
      final f = await _farms();
      return f.length == 1 ? f.first.$1 : null;
    } catch (_) {
      return null;
    }
  }

  Future<void> addGroup() async {
    final farm = await _onlyFarm();
    if (!context.mounted) return;
    final body = await showRecordForm(
      context,
      title: l.addGroup,
      fields: groupFields(),
      creating: true,
      initial: {'kind': 'herd', 'farm_id': ?farm},
      keyPrefix: 'group-form',
    );
    if (body == null) return;
    try {
      _saved(await ref.read(workListProvider('animal_groups').notifier).record(body));
    } catch (e) {
      _error(e);
    }
  }

  /// [group] preselects the group (and its farm, species).
  Future<void> addAnimal({WorkRow? group}) async {
    final farm = group?.json['farm_id'] as String? ?? await _onlyFarm();
    if (!context.mounted) return;
    final body = await showRecordForm(
      context,
      title: l.addAnimal,
      fields: animalFields(creating: true),
      creating: true,
      initial: {
        'sex': 'f',
        'origin': 'born',
        'farm_id': ?farm,
        'group_id': ?group?.id,
        'species_id': ?group?.json['species_id'],
      },
      keyPrefix: 'animal-form',
    );
    if (body == null) return;
    // The server takes the farm from the group: a farm picked as well could disagree with it.
    if (body['group_id'] != null) body.remove('farm_id');
    if (body['group_id'] == null && body['farm_id'] == null) {
      _error(ApiException('validation_failed', '${l.farm} / ${l.animalGroup}'));
      return;
    }
    try {
      _saved(await ref.read(workListProvider('animals').notifier).record(body));
      if (group != null) ref.invalidate(livestockChildrenProvider);
    } catch (e) {
      _error(e);
    }
  }

  /// Add any number of animals with numbered tags (PREFIX-001 …) into [group]: the server creates them in one
  /// statement per request (`action: add`); very large flocks go in requests of [bulkChunk]. Through the Outbox, so
  /// it works offline. Returns the number added (queued ones count as added).
  Future<int> addSeveral(WorkRow group) async {
    final plan = await showDialog<BulkPlan>(
      context: context,
      builder: (_) => _BulkDialog(prefix: '${group.title.toUpperCase().replaceAll(' ', '')}-'),
    );
    if (plan == null) return 0;
    var added = 0, queued = false;
    try {
      for (var from = plan.first; from < plan.first + plan.count; from += bulkChunk) {
        final n = (plan.first + plan.count - from).clamp(0, bulkChunk);
        final res = await _repo.animalBulk(group.id, {
          'action': 'add',
          'prefix': plan.prefix,
          'first': from,
          'count': n,
          'width': plan.width,
          'sex': plan.sex,
          'species_id': group.json['species_id'],
        });
        queued = queued || res == null;
        added += n;
      }
    } catch (e) {
      _error(e);
    }
    _afterBulk();
    if (context.mounted && added > 0) {
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(queued ? '${l.animalsAdded(added)} · ${l.waitingToSync}' : l.animalsAdded(added))),
      );
    }
    return added;
  }

  void _afterBulk() {
    ref.invalidate(livestockChildrenProvider);
    ref.invalidate(groupAnimalsProvider);
    ref.invalidate(livestockRowProvider);
    ref.invalidate(workListProvider('animals'));
    ref.invalidate(workListProvider('animal_groups'));
  }

  Future<bool> _bulk(String groupId, Map<String, dynamic> body, Set<String>? ids) async {
    try {
      final res = await _repo.animalBulk(groupId, {...body, 'animal_ids': ?ids?.toList()});
      _afterBulk();
      if (context.mounted) {
        final n = (res?['changed'] as num?)?.toInt();
        ScaffoldMessenger.of(
          context,
        ).showSnackBar(SnackBar(content: Text(n == null ? l.waitingToSync : l.animalsChanged(n))));
      }
      return true;
    } catch (e) {
      _error(e);
      return false;
    }
  }

  /// Record one event for the selected animals of a group ([ids] null = every animal of the group on the farm).
  Future<bool> bulkRecord(String groupId, Set<String>? ids) async {
    final body = await showRecordForm(
      context,
      title: l.record,
      fields: [
        FieldSpec(
          'kind',
          l.eventKind,
          FieldKind.choice,
          required: true,
          options: [for (final k in bulkEventKinds) (k, eventKindLabel(l, k))],
        ),
        FieldSpec('date', l.date, FieldKind.date, required: true),
        FieldSpec('result', l.resultLabel, FieldKind.text),
        ..._doseFields(),
        FieldSpec('notes', l.notesLabel, FieldKind.multiline),
      ],
      creating: true,
      initial: {'date': ymd(DateTime.now())},
      keyPrefix: 'bulk-event-form',
    );
    if (body == null) return false;
    return _bulk(groupId, {'action': 'event', ...withDose(body)}, ids);
  }

  Future<bool> bulkMove(String groupId, Set<String>? ids) async {
    final body = await showRecordForm(
      context,
      title: l.moveAnimal,
      fields: [
        FieldSpec('to_group_id', l.moveToGroup, FieldKind.ref, required: true, load: _groups),
        FieldSpec('date', l.date, FieldKind.date, required: true),
      ],
      creating: true,
      initial: {'date': ymd(DateTime.now())},
      keyPrefix: 'move-form',
    );
    if (body == null) return false;
    return _bulk(groupId, {
      'action': 'event',
      'kind': 'move',
      'date': body['date'],
      'measures': {'to_group_id': body['to_group_id']},
    }, ids);
  }

  /// Sold / died / culled / missing for the selection (died is recorded as death events, so it stays in the history).
  Future<bool> bulkExit(String groupId, Set<String>? ids) async {
    final body = await showRecordForm(
      context,
      title: l.animalLeft,
      fields: [
        FieldSpec(
          'status',
          l.statusLabel,
          FieldKind.choice,
          required: true,
          options: [
            for (final s in const ['sold', 'dead', 'culled', 'missing']) (s, animalStatusLabel(l, s)),
          ],
        ),
        FieldSpec('exit_on', l.exitOn, FieldKind.date, required: true),
        FieldSpec('exit_reason', l.exitReason, FieldKind.choice, load: () => _api.lookups('animal_exit_reason', _lang)),
        FieldSpec('notes', l.notesLabel, FieldKind.multiline),
      ],
      creating: true,
      initial: {'status': 'sold', 'exit_on': ymd(DateTime.now())},
      keyPrefix: 'exit-form',
    );
    if (body == null) return false;
    if (body['status'] == 'dead') {
      return _bulk(groupId, {
        'action': 'event',
        'kind': 'death',
        'date': body['exit_on'],
        'notes': ?body['notes'],
      }, ids);
    }
    final req = {
      'action': 'status',
      'status': body['status'],
      'exit_on': body['exit_on'],
      'exit_reason': ?body['exit_reason'],
    };
    try {
      await _withReason((reason) => _repo.animalBulk(groupId, {...req, 'withdrawal_override': ?reason, 'animal_ids': ?ids?.toList()}));
      _afterBulk();
      return true;
    } catch (e) {
      _error(e);
      return false;
    }
  }

  /// Runs [send]; when the server answers meat_withdrawal (RULES §16) asks for the reason and sends again with it.
  /// Throws what [send] throws otherwise, or a cancelled exception when the user gives no reason.
  Future<T> _withReason<T>(Future<T> Function(String? reason) send) async {
    try {
      return await send(null);
    } catch (e) {
      final x = ApiException.from(e);
      if (x.code != 'meat_withdrawal' || !context.mounted) rethrow;
      final reason = await askWithdrawalReason(context, x.message);
      if (reason == null) throw ApiException('cancelled', x.message);
      return send(reason);
    }
  }

  /// Change or delete a recorded event. The server recomputes what it changed (weight, group, death, flock count);
  /// the kind and the animal/group stay (delete and record again to change those).
  Future<bool> editEvent(WorkRow e) async {
    final m = ((e.json['measures'] as Map?) ?? const {}).cast<String, dynamic>();
    final kind = e.kind ?? 'note';
    final body = await showRecordForm(
      context,
      title: eventKindLabel(l, kind),
      fields: [
        FieldSpec('date', l.date, FieldKind.date, required: true),
        if (kind == 'weight') FieldSpec('weight_kg', l.weightKg, FieldKind.number, required: true, min: 0),
        if (kind == 'move') FieldSpec('to_group_id', l.moveToGroup, FieldKind.ref, required: true, load: _groups),
        if (e.json['group_id'] != null) FieldSpec('count', l.countLabel, FieldKind.integer, min: 0),
        if (kind == 'pregnancy_check')
          FieldSpec(
            'result',
            l.resultLabel,
            FieldKind.choice,
            required: true,
            options: [('pregnant', l.pregnant), ('open', l.notPregnant)],
          )
        else
          FieldSpec('result', l.resultLabel, FieldKind.text),
        if (kind == 'service' || kind == 'pregnancy_check')
          FieldSpec('expected_on', l.expectedOn, FieldKind.date, helper: l.expectedOnHelp),
        if (healthKinds.contains(kind)) ..._doseFields(),
        FieldSpec('notes', l.notesLabel, FieldKind.multiline),
      ],
      initial: {
        ...e.json,
        'weight_kg': ?m['weight_kg'],
        'to_group_id': ?m['to_group_id'],
        'count': ?m['count'],
        'milk_withdrawal_days': ?m['milk_withdrawal_days'],
        'meat_withdrawal_days': ?m['meat_withdrawal_days'],
      },
      canDelete: true,
      keyPrefix: 'event-edit',
    );
    if (body == null || body.isEmpty) return false;
    try {
      if (body['_delete'] == true) {
        await _repo.delete('animal_events', e.id);
      } else {
        final changes = {...body};
        final w = changes.remove('weight_kg'), to = changes.remove('to_group_id'), n = changes.remove('count');
        final milk = changes.remove('milk_withdrawal_days'), meat = changes.remove('meat_withdrawal_days');
        const mKeys = ['weight_kg', 'to_group_id', 'count', 'milk_withdrawal_days', 'meat_withdrawal_days'];
        if (mKeys.any(body.containsKey)) {
          final user = {
            for (final x in m.entries)
              if (!x.key.startsWith('_')) x.key: x.value,
          };
          changes['measures'] = {
            ...user,
            if (body.containsKey('weight_kg')) 'weight_kg': w,
            if (body.containsKey('to_group_id')) 'to_group_id': to,
            if (body.containsKey('count')) 'count': n,
            if (body.containsKey('milk_withdrawal_days')) 'milk_withdrawal_days': milk,
            if (body.containsKey('meat_withdrawal_days')) 'meat_withdrawal_days': meat,
          }..removeWhere((k, v) => v == null && k.endsWith('_withdrawal_days'));
        }
        await _repo.patch('animal_events', e, changes);
      }
      _afterBulk();
      return true;
    } catch (err) {
      _error(err);
      return false;
    }
  }

  /// Edit an animal or group; returns true when something changed (or it was deleted).
  Future<bool> edit(String table, WorkRow row) async {
    final isAnimal = table == 'animals';
    final body = await showRecordForm(
      context,
      title: isAnimal ? l.editAnimal : l.editGroup,
      fields: isAnimal ? animalFields(creating: false) : groupFields(),
      initial: row.json,
      canDelete: true,
      keyPrefix: isAnimal ? 'animal-form' : 'group-form',
    );
    if (body == null || body.isEmpty) return false;
    try {
      if (body['_delete'] == true) {
        await _repo.delete(table, row.id);
      } else {
        await _repo.patch(table, row, body);
      }
      ref.invalidate(workListProvider(table));
      return true;
    } catch (e) {
      _error(e);
      return false;
    }
  }

  /// Record what happened to an animal ([animalId]) or a whole group ([groupId]).
  Future<bool> recordEvent({String? animalId, String? groupId}) async {
    final body = await showRecordForm(
      context,
      title: l.record,
      fields: [
        FieldSpec(
          'kind',
          l.eventKind,
          FieldKind.choice,
          required: true,
          options: [
            for (final k in eventKinds)
              if (animalId != null ||
                  const {
                    'birth',
                    'death',
                    'vaccination',
                    'deworming',
                    'treatment',
                    'illness',
                    'vet_visit',
                    'note',
                  }.contains(k))
                (k, eventKindLabel(l, k)),
          ],
        ),
        FieldSpec('date', l.date, FieldKind.date, required: true),
        if (animalId != null) FieldSpec('weight_kg', l.weightKg, FieldKind.number, min: 0),
        if (groupId != null) FieldSpec('count', l.countLabel, FieldKind.integer, min: 0),
        FieldSpec('result', l.resultLabel, FieldKind.text),
        ..._doseFields(),
        FieldSpec('notes', l.notesLabel, FieldKind.multiline),
      ],
      creating: true,
      initial: {'date': ymd(DateTime.now())},
      keyPrefix: 'event-form',
    );
    if (body == null) return false;
    final w = body.remove('weight_kg'), n = body.remove('count');
    return _event({
      ...withDose(body, {'weight_kg': ?w, 'count': ?n}),
      'animal_id': ?animalId,
      'group_id': ?groupId,
    });
  }

  /// Vaccination / deworming / treatment of an animal or a whole group, with the medicine from stock.
  Future<bool> recordHealth({String? animalId, String? groupId}) async {
    final body = await showRecordForm(
      context,
      title: l.healthAction,
      fields: [
        FieldSpec(
          'kind',
          l.eventKind,
          FieldKind.choice,
          required: true,
          options: [for (final k in healthKinds) (k, eventKindLabel(l, k))],
        ),
        FieldSpec('date', l.date, FieldKind.date, required: true),
        ..._doseFields(),
        FieldSpec('result', l.resultLabel, FieldKind.text),
        FieldSpec('notes', l.notesLabel, FieldKind.multiline),
      ],
      creating: true,
      initial: {'kind': 'treatment', 'date': ymd(DateTime.now())},
      keyPrefix: 'health-form',
    );
    if (body == null) return false;
    return _event({...withDose(body), 'animal_id': ?animalId, 'group_id': ?groupId});
  }

  /// Service → pregnancy check → birth (young created by the server) → dry-off, for a female.
  Future<bool> breeding(WorkRow animal) async {
    final kind = await showModalBottomSheet<String>(
      context: context,
      showDragHandle: true,
      builder: (c) => SafeArea(
        child: ListView(
          shrinkWrap: true,
          children: [
            for (final k in const ['service', 'pregnancy_check', 'birth', 'dry_off'])
              ListTile(
                key: Key('breed-$k'),
                leading: Icon(eventIcon(k)),
                title: Text(eventKindLabel(l, k)),
                onTap: () => Navigator.of(c).pop(k),
              ),
          ],
        ),
      ),
    );
    if (kind == null || !context.mounted) return false;
    final today = {'date': ymd(DateTime.now())};
    final (List<FieldSpec> fields, Map<String, dynamic> initial, String prefix) = switch (kind) {
      'service' => (
        [
          FieldSpec('date', l.date, FieldKind.date, required: true),
          FieldSpec(
            'method',
            l.serviceMethod,
            FieldKind.choice,
            required: true,
            options: [('ai', l.methodAi), ('bull', l.methodBull)],
          ),
          FieldSpec('sire_id', l.sireAnimal, FieldKind.ref, load: _bulls),
          FieldSpec('item_id', l.semenStraw, FieldKind.ref, load: _items),
          FieldSpec('qty', l.doseQty, FieldKind.number, min: 0, helper: l.doseQtyHelp),
          FieldSpec('sire_text', l.sireText, FieldKind.text),
          FieldSpec('expected_on', l.expectedOn, FieldKind.date, helper: l.expectedOnHelp),
          FieldSpec('notes', l.notesLabel, FieldKind.multiline),
        ],
        {...today, 'method': 'ai'},
        'service-form',
      ),
      'pregnancy_check' => (
        [
          FieldSpec('date', l.date, FieldKind.date, required: true),
          FieldSpec(
            'result',
            l.resultLabel,
            FieldKind.choice,
            required: true,
            options: [('pregnant', l.pregnant), ('open', l.notPregnant)],
          ),
          FieldSpec('expected_on', l.expectedOn, FieldKind.date, helper: l.expectedOnHelp),
          FieldSpec('notes', l.notesLabel, FieldKind.multiline),
        ],
        {...today, 'result': 'pregnant'},
        'pc-form',
      ),
      'birth' => (
        [
          FieldSpec('date', l.date, FieldKind.date, required: true),
          for (final n in const [1, 2]) ...[
            FieldSpec('tag$n', l.youngTag(n), FieldKind.text, required: n == 1),
            FieldSpec('sex$n', l.youngSex(n), FieldKind.choice, options: [('f', l.female), ('m', l.male)]),
            FieldSpec('name$n', l.youngName(n), FieldKind.text),
          ],
          FieldSpec('result', l.resultLabel, FieldKind.text),
          FieldSpec('notes', l.notesLabel, FieldKind.multiline),
        ],
        {...today, 'sex1': 'f', 'sex2': 'f'},
        'birth-form',
      ),
      _ => (
        [
          FieldSpec('date', l.date, FieldKind.date, required: true),
          FieldSpec('notes', l.notesLabel, FieldKind.multiline),
        ],
        today,
        'dryoff-form',
      ),
    };
    final body = await showRecordForm(
      context,
      title: eventKindLabel(l, kind),
      fields: fields,
      creating: true,
      initial: initial,
      keyPrefix: prefix,
    );
    if (body == null) return false;
    final b = {...body};
    final measures = <String, dynamic>{};
    if (kind == 'service') {
      for (final k in const ['method', 'sire_id', 'sire_text']) {
        final v = b.remove(k);
        if (v != null && v != '') measures[k] = v;
      }
    }
    if (kind == 'birth') {
      measures['offspring'] = [
        for (final n in const [1, 2])
          if ((b['tag$n'] as String? ?? '').trim().isNotEmpty)
            {'tag': (b['tag$n'] as String).trim(), 'sex': b['sex$n'] ?? 'f', 'name': ?b['name$n']},
      ];
      for (final n in const [1, 2]) {
        b
          ..remove('tag$n')
          ..remove('sex$n')
          ..remove('name$n');
      }
    }
    final ok = await _event({...b, 'kind': kind, 'animal_id': animal.id, 'measures': measures});
    if (ok && kind == 'birth') {
      ref.invalidate(workListProvider('animals'));
      ref.invalidate(groupAnimalsProvider);
    }
    return ok;
  }

  Future<bool> _event(Map<String, dynamic> body) async {
    try {
      _saved(await ref.read(workListProvider('animal_events').notifier).record(body));
      ref.invalidate(livestockChildrenProvider);
      return true;
    } catch (e) {
      _error(e);
      return false;
    }
  }

  /// Move an animal to another group (an event of kind move; the server updates the animal).
  Future<bool> move(WorkRow animal) async {
    final body = await showRecordForm(
      context,
      title: l.moveAnimal,
      fields: [
        FieldSpec('to_group_id', l.moveToGroup, FieldKind.ref, required: true, load: _groups),
        FieldSpec('date', l.date, FieldKind.date, required: true),
      ],
      creating: true,
      initial: {'date': ymd(DateTime.now())},
      keyPrefix: 'move-form',
    );
    if (body == null) return false;
    return _event({
      'animal_id': animal.id,
      'kind': 'move',
      'date': body['date'],
      'measures': {'to_group_id': body['to_group_id']},
    });
  }

  /// Sold, died or culled: a death event for deaths (kept in the history), a status change otherwise.
  Future<bool> exit(WorkRow animal) async {
    final body = await showRecordForm(
      context,
      title: l.animalLeft,
      fields: [
        FieldSpec(
          'status',
          l.statusLabel,
          FieldKind.choice,
          required: true,
          options: [for (final s in exitStatuses) (s, animalStatusLabel(l, s))],
        ),
        FieldSpec('exit_on', l.exitOn, FieldKind.date, required: true),
        FieldSpec('exit_reason', l.exitReason, FieldKind.choice, load: () => _api.lookups('animal_exit_reason', _lang)),
        FieldSpec('notes', l.notesLabel, FieldKind.multiline),
      ],
      creating: true,
      initial: {'status': 'sold', 'exit_on': ymd(DateTime.now())},
      keyPrefix: 'exit-form',
    );
    if (body == null) return false;
    if (body['status'] == 'dead') {
      final ok = await _event({
        'animal_id': animal.id,
        'kind': 'death',
        'date': body['exit_on'],
        'notes': ?body['notes'],
      });
      if (!ok || body['exit_reason'] == null) return ok;
      try {
        final fresh = await _repo.get('animals', animal.id);
        await _repo.patch('animals', fresh, {'exit_reason': body['exit_reason']});
      } catch (_) {} // the death itself is recorded; the reason can be set later from Edit
      return true;
    }
    try {
      await _withReason(
        (reason) => _repo.patch('animals', animal, {
          'status': body['status'],
          'exit_on': body['exit_on'],
          'exit_reason': ?body['exit_reason'],
          'withdrawal_override': ?reason,
        }),
      );
      ref.invalidate(workListProvider('animals'));
      return true;
    } catch (e) {
      _error(e);
      return false;
    }
  }
}

/// Asks why an animal in its meat withdrawal must leave now; null when cancelled.
Future<String?> askWithdrawalReason(BuildContext context, String message) =>
    showDialog<String>(context: context, builder: (_) => _ReasonDialog(message: message));

class _ReasonDialog extends StatefulWidget {
  const _ReasonDialog({required this.message});
  final String message;
  @override
  State<_ReasonDialog> createState() => _ReasonDialogState();
}

class _ReasonDialogState extends State<_ReasonDialog> {
  final _c = TextEditingController();

  @override
  void dispose() {
    _c.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return AlertDialog(
      title: Text(l.withdrawalReasonTitle),
      scrollable: true,
      content: Column(
        mainAxisSize: MainAxisSize.min,
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Text(widget.message),
          const SizedBox(height: 8),
          Text(l.withdrawalReasonHelp),
          TextField(
            key: const Key('withdrawal-reason'),
            controller: _c,
            maxLength: 300,
            decoration: InputDecoration(labelText: l.withdrawalReason),
          ),
        ],
      ),
      actions: [
        TextButton(onPressed: () => Navigator.of(context).pop(), child: Text(l.cancel)),
        FilledButton(
          key: const Key('withdrawal-reason-save'),
          onPressed: () {
            final t = _c.text.trim();
            if (t.isNotEmpty) Navigator.of(context).pop(t);
          },
          child: Text(l.save),
        ),
      ],
    );
  }
}

/// What "Add several" will create: tags [prefix] + number from [first], [count] animals of [sex]. The number is
/// zero-padded to the digits of the last number (at least 3), like the server: 1..25000 → L-00001 … L-25000.
class BulkPlan {
  const BulkPlan(this.prefix, this.first, this.count, this.sex);
  final String prefix, sex;
  final int first, count;

  int get width => [(first + count - 1).toString().length, 3].reduce((a, b) => a > b ? a : b);
  String tag(int n) => '$prefix${n.toString().padLeft(width, '0')}';
}

class _BulkDialog extends StatefulWidget {
  const _BulkDialog({required this.prefix});
  final String prefix;
  @override
  State<_BulkDialog> createState() => _BulkDialogState();
}

class _BulkDialogState extends State<_BulkDialog> {
  late final _prefix = TextEditingController(text: widget.prefix);
  final _first = TextEditingController(text: '1'), _count = TextEditingController(text: '10');
  String _sex = 'f';

  @override
  void dispose() {
    _prefix.dispose();
    _first.dispose();
    _count.dispose();
    super.dispose();
  }

  BulkPlan? get _plan {
    final a = int.tryParse(_first.text), n = int.tryParse(_count.text);
    final p = _prefix.text.trim();
    if (a == null || a < 0 || n == null || n < 1 || p.isEmpty) return null;
    return BulkPlan(p, a, n, _sex);
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final plan = _plan;
    void changed(String _) => setState(() {});
    return AlertDialog(
      title: Text(l.addSeveral),
      scrollable: true,
      content: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          TextField(
            key: const Key('bulk-prefix'),
            controller: _prefix,
            decoration: InputDecoration(labelText: l.tagPrefix),
            onChanged: changed,
          ),
          TextField(
            key: const Key('bulk-first'),
            controller: _first,
            keyboardType: TextInputType.number,
            decoration: InputDecoration(labelText: l.firstNumber),
            onChanged: changed,
          ),
          TextField(
            key: const Key('bulk-count'),
            controller: _count,
            keyboardType: TextInputType.number,
            decoration: InputDecoration(labelText: l.howMany),
            onChanged: changed,
          ),
          DropdownButtonFormField<String>(
            initialValue: _sex,
            decoration: InputDecoration(labelText: l.sex),
            items: [
              DropdownMenuItem(value: 'f', child: Text(l.female)),
              DropdownMenuItem(value: 'm', child: Text(l.male)),
            ],
            onChanged: (v) => setState(() => _sex = v ?? _sex),
          ),
          if (plan != null)
            Padding(
              padding: const EdgeInsets.only(top: 12),
              child: Text(l.tagsPreview(plan.tag(plan.first), plan.tag(plan.first + plan.count - 1))),
            ),
        ],
      ),
      actions: [
        TextButton(onPressed: () => Navigator.of(context).pop(), child: Text(l.cancel)),
        FilledButton(
          key: const Key('bulk-save'),
          onPressed: plan == null ? null : () => Navigator.of(context).pop(plan),
          child: Text(l.save),
        ),
      ],
    );
  }
}
