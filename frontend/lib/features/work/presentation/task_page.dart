import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth, EmptyState;
import '../../../shared/widgets/photo_strip.dart';
import '../application/work_controllers.dart';
import '../data/work_repository.dart';
import 'record_lines.dart';
import 'work_fields.dart';
import 'work_labels.dart';

const taskStatuses = ['todo', 'in_progress', 'blocked', 'done', 'cancelled'];

final workRowProvider = FutureProvider.autoDispose.family<WorkRow, (String, String)>(
  (ref, k) => ref.read(workRepositoryProvider).get(k.$1, k.$2),
);

/// Task page (TODO 17): edit an existing task (title, type, status, priority, due date, assignee, notes),
/// see and remove its work lines, add photos, delete it. Offline rows open read-only.
class TaskPage extends ConsumerStatefulWidget {
  const TaskPage({super.key, required this.taskId});
  final String taskId;
  @override
  ConsumerState<TaskPage> createState() => _TaskPageState();
}

class _TaskPageState extends ConsumerState<TaskPage> {
  WorkRow? _row;
  final _title = TextEditingController(), _notes = TextEditingController();
  String? _type, _assignee;
  String _status = 'todo', _priority = 'normal';
  DateTime? _due;
  bool _saving = false;

  void _fill(WorkRow r) {
    _row = r;
    _title.text = r.title;
    _notes.text = r.json['notes'] as String? ?? '';
    _type = r.type;
    _assignee = r.json['assignee_id'] as String?;
    _status = r.status.isEmpty ? 'todo' : r.status;
    _priority = r.priority;
    _due = r.dueAt;
  }

  @override
  void dispose() {
    _title.dispose();
    _notes.dispose();
    super.dispose();
  }

  void _reloadLists() {
    ref.invalidate(workListProvider('activities'));
    ref.invalidate(todayProvider);
    ref.invalidate(workRowProvider(('activities', widget.taskId)));
  }

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    final r = _row;
    if (r == null) return;
    setState(() => _saving = true);
    final changes = <String, dynamic>{
      'title': _title.text.trim(),
      'notes': _notes.text.trim(),
      'type': ?_type,
      'status': _status,
      'priority': _priority,
      'due_at': _due == null ? null : DateTime(_due!.year, _due!.month, _due!.day, 18).toUtc().toIso8601String(),
      if (ref.read(canProvider('tasks_assign.edit'))) 'assignee_id': _assignee,
    };
    try {
      final saved = await ref.read(workRepositoryProvider).patch('activities', r, changes);
      if (!mounted) return;
      setState(() => _fill(saved));
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(saved.queued ? l.savedOffline : l.saved)));
      _reloadLists();
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  Future<void> _delete() async {
    final l = AppLocalizations.of(context);
    final ok = await showDialog<bool>(
      context: context,
      builder: (c) => AlertDialog(
        title: Text(l.deleteTaskQ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('task-delete-ok'),
            onPressed: () => Navigator.pop(c, true),
            child: Text(l.delete),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    try {
      final sent = await ref.read(workRepositoryProvider).delete('activities', widget.taskId);
      _reloadLists();
      if (!sent && mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.savedOffline)));
      if (mounted) context.pop();
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(workRowProvider(('activities', widget.taskId)));
    final r = async.value;
    if (r != null && (_row == null || _row!.version < r.version)) _fill(r);
    final canEdit = ref.watch(canProvider('activities.edit')) && r != null && !r.pending;
    return Scaffold(
      appBar: AppBar(
        title: Text(l.task),
        actions: [
          if (canEdit) TextButton(key: const Key('task-save'), onPressed: _saving ? null : _save, child: Text(l.save)),
          if (ref.watch(canProvider('activities.delete')) && r != null && !r.pending)
            IconButton(
              key: const Key('task-delete'),
              tooltip: l.delete,
              onPressed: _delete,
              icon: const Icon(Icons.delete_outline),
            ),
        ],
      ),
      body: ContentWidth(
        child: switch (async) {
          AsyncValue(value: != null) => ListView(
            key: const Key('task-form'),
            padding: const EdgeInsets.all(Tokens.md),
            children: [
              if (r!.pending) Text(l.waitingToSync),
              if (r.json['cover_absence_id'] != null)
                ListTile(
                  contentPadding: EdgeInsets.zero,
                  leading: const Icon(Icons.swap_horiz),
                  title: Text(l.coveringForAbsence),
                ),
              TextField(
                key: const Key('task-title'),
                controller: _title,
                enabled: canEdit,
                decoration: InputDecoration(labelText: l.taskTitle),
              ),
              LookupDropdown(
                key: const Key('task-type'),
                list: 'activity_type',
                label: l.activityType,
                value: _type,
                onChanged: canEdit ? (v) => setState(() => _type = v) : null,
              ),
              DropdownButtonFormField<String>(
                key: const Key('task-status'),
                isExpanded: true,
                initialValue: _status,
                decoration: InputDecoration(labelText: l.statusLabel),
                items: [for (final s in taskStatuses) DropdownMenuItem(value: s, child: Text(statusLabel(l, s)))],
                onChanged: canEdit ? (v) => setState(() => _status = v ?? _status) : null,
              ),
              DropdownButtonFormField<String>(
                key: const Key('task-priority'),
                isExpanded: true,
                initialValue: _priority,
                decoration: InputDecoration(labelText: l.priority),
                items: [for (final p in priorities) DropdownMenuItem(value: p, child: Text(priorityLabel(l, p)))],
                onChanged: canEdit ? (v) => setState(() => _priority = v ?? _priority) : null,
              ),
              DateTile(
                label: l.dueDate,
                value: _due,
                onPick: (d) {
                  if (canEdit) setState(() => _due = d);
                },
                onClear: canEdit ? () => setState(() => _due = null) : null,
              ),
              if (ref.watch(canProvider('tasks_assign.edit')))
                MemberDropdown(value: _assignee, onChanged: canEdit ? (v) => setState(() => _assignee = v) : null),
              TextField(
                key: const Key('task-notes'),
                controller: _notes,
                enabled: canEdit,
                maxLines: 3,
                decoration: InputDecoration(labelText: l.notesNoNames),
              ),
              if (!r.pending) ...[
                const SizedBox(height: Tokens.md),
                _Lines(taskId: widget.taskId, canEdit: canEdit),
                const SizedBox(height: Tokens.md),
                PhotoStrip(
                  entity: 'activities',
                  entityId: widget.taskId,
                  canAdd: ref.watch(canProvider('activities.create')),
                  canRemove: canEdit,
                ),
              ],
            ],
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

final _linesProvider = FutureProvider.autoDispose.family<Map<String, dynamic>, String>(
  (ref, id) => ref.read(workRepositoryProvider).lines(id),
);

/// Inputs, labour, machine and energy/fuel lines of a task, each removable; more can be added (M10c-B10), offline too.
class _Lines extends ConsumerWidget {
  const _Lines({required this.taskId, required this.canEdit});
  final String taskId;
  final bool canEdit;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final async = ref.watch(_linesProvider(taskId));
    final d = async.value;
    if (d == null) return const SizedBox.shrink(); // offline or no rights: no line section
    List<Map<String, dynamic>> rows(String k) => [
      for (final x in (d[k] as List? ?? const [])) (x as Map).cast<String, dynamic>(),
    ];
    final lines = [
      for (final x in rows('inputs'))
        (
          'inputs',
          x,
          Icons.science_outlined,
          '${x['item_name'] ?? ''}',
          ['${x['qty'] ?? ''} ${x['unit'] ?? ''}'.trim()],
        ),
      for (final x in rows('labour'))
        (
          'labour',
          x,
          Icons.person_outline,
          '${x['person_name'] ?? ''}',
          [if (x['hours'] != null) l.hoursN('${x['hours']}'), if (x['units'] != null) l.piecesN('${x['units']}')],
        ),
      for (final x in rows('machine'))
        (
          'machine',
          x,
          Icons.agriculture_outlined,
          '${x['asset_name'] ?? ''}',
          [if (x['hours'] != null) l.hoursN('${x['hours']}'), if (x['fuel_l'] != null) '${x['fuel_l']} L'],
        ),
      for (final x in rows('resources'))
        ('resources', x, Icons.bolt_outlined, '${x['kind'] ?? ''}', ['${x['qty'] ?? ''} ${x['unit'] ?? ''}']),
    ];
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Text(l.workLines, style: Theme.of(context).textTheme.titleMedium),
        if (lines.isEmpty) Text(l.noWorkLines, style: Theme.of(context).textTheme.bodySmall),
        for (final (kind, x, icon, title, parts) in lines)
          ListTile(
            key: Key('line-$kind-${x['id']}'),
            contentPadding: EdgeInsets.zero,
            leading: Icon(icon),
            title: Text(title, overflow: TextOverflow.ellipsis),
            subtitle: parts.isEmpty ? null : Text(parts.join(' · ')),
            trailing: !canEdit
                ? null
                : IconButton(
                    tooltip: l.delete,
                    icon: const Icon(Icons.delete_outline),
                    onPressed: () async {
                      try {
                        final sent = await ref
                            .read(workRepositoryProvider)
                            .deleteLine(taskId, kind, x['id'] as String);
                        ref.invalidate(_linesProvider(taskId));
                        if (!sent && context.mounted) {
                          ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.savedOffline)));
                        }
                      } catch (e) {
                        if (context.mounted) {
                          ScaffoldMessenger.of(
                            context,
                          ).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
                        }
                      }
                    },
                  ),
          ),
        if (canEdit)
          Wrap(
            spacing: Tokens.sm,
            children: [
              for (final (kind, perm, label, icon) in [
                ('inputs', 'stock.view', l.addInput, Icons.science_outlined),
                ('labour', 'people.view', l.addWorker, Icons.person_add_alt_outlined),
                ('machine', 'assets.view', l.addMachine, Icons.agriculture_outlined),
                ('resources', 'energy.create', l.addFuel, Icons.local_gas_station_outlined),
              ])
                if (ref.watch(canProvider(perm)))
                  TextButton.icon(
                    key: Key('task-add-$kind'),
                    onPressed: () => _add(context, ref, kind),
                    icon: Icon(icon),
                    label: Text(label),
                  ),
            ],
          ),
      ],
    );
  }

  /// Adds one line to this task (through the Outbox: works offline, replayed once).
  Future<void> _add(BuildContext context, WidgetRef ref, String kind) async {
    final l = AppLocalizations.of(context);
    final repo = ref.read(workRepositoryProvider);
    Future<List<Map<String, dynamic>>> pick(String path) async {
      try {
        return await repo.pickOptions(path);
      } catch (_) {
        return const [];
      }
    }

    final items = kind == 'inputs' ? await pick('/v1/items') : const <Map<String, dynamic>>[];
    final people = kind == 'labour' ? await pick('/v1/people') : const <Map<String, dynamic>>[];
    final assets = kind == 'machine' ? await pick('/v1/assets') : const <Map<String, dynamic>>[];
    if (!context.mounted) return;
    final line = await askLine(
      context,
      kind,
      items: items,
      people: people,
      assets: assets,
      seeMoney: ref.read(seeMoneyProvider),
    );
    if (line == null || !context.mounted) return;
    line.remove('_label');
    try {
      final sent = await repo.addLine(taskId, kind, line);
      ref.invalidate(_linesProvider(taskId));
      if (context.mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(sent ? l.saved : l.savedOffline)));
      }
    } catch (e) {
      if (context.mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
      }
    }
  }
}
