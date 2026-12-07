import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth;
import '../application/work_controllers.dart';
import '../data/work_repository.dart';
import 'record_sheet.dart' show PlaceOption, placeOptions;
import 'work_fields.dart';
import 'work_labels.dart';

/// "Every 3 days", "Weekly on Mon, Thu"… for a schedule's rrule ({freq, interval, weekdays}).
String ruleLabel(AppLocalizations l, MaterialLocalizations ml, Map<String, dynamic>? r) {
  if (r == null) return '';
  final n = (r['interval'] as num?)?.toInt() ?? 1;
  switch (r['freq']) {
    case 'weekly':
      final days = [for (final d in (r['weekdays'] as List? ?? const [])) ml.narrowWeekdays[(d as num).toInt() % 7]];
      return [n == 1 ? l.everyWeek : l.everyNWeeks(n), if (days.isNotEmpty) days.join(' ')].join(' · ');
    case 'every_n_days':
      return l.everyNDays(n);
    default:
      return l.everyDay;
  }
}

/// Create or edit a recurring task schedule (TODO 17). The server's daily job turns it into tasks.
class ScheduleForm extends ConsumerStatefulWidget {
  const ScheduleForm({super.key, this.row});
  final WorkRow? row;
  @override
  ConsumerState<ScheduleForm> createState() => _ScheduleFormState();
}

class _ScheduleFormState extends ConsumerState<ScheduleForm> {
  late final Map<String, dynamic> _j = {...?widget.row?.json};
  late final _title = TextEditingController(text: _j['title'] as String? ?? '');
  late final _notes = TextEditingController(text: _j['notes'] as String? ?? '');
  late String _freq = ((_j['rrule'] as Map?)?['freq'] as String?) ?? 'weekly';
  late int _interval = (((_j['rrule'] as Map?)?['interval'] as num?) ?? 1).toInt();
  late final Set<int> _days = {
    for (final d in ((_j['rrule'] as Map?)?['weekdays'] as List? ?? const [])) (d as num).toInt(),
  };
  final List<PlaceOption> _places = placeOptions();
  PlaceOption? _place;
  bool _saving = false;

  @override
  void initState() {
    super.initState();
    for (final k in const ['plot_id', 'field_id']) {
      final id = _j[k];
      if (id != null && _place == null) _place = _places.where((p) => p.key == k && p.id == id).firstOrNull;
    }
  }

  @override
  void dispose() {
    _title.dispose();
    _notes.dispose();
    super.dispose();
  }

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    if (_title.text.trim().isEmpty || _j['type'] == null || (widget.row == null && _place == null)) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.scheduleNeeds)));
      return;
    }
    setState(() => _saving = true);
    final body = <String, dynamic>{
      if (widget.row == null) _place!.key: _place!.id,
      'title': _title.text.trim(),
      'type': _j['type'],
      'priority': _j['priority'] ?? 'normal',
      if (ref.read(canProvider('tasks_assign.create'))) 'assignee_id': _j['assignee_id'],
      'rrule': {
        'freq': _freq,
        if (_freq != 'daily') 'interval': _interval,
        if (_freq == 'weekly' && _days.isNotEmpty) 'weekdays': (_days.toList()..sort()),
      },
      'next_run': ?_j['next_run'],
      'until_date': _j['until_date'],
      'active': _j['active'] ?? true,
      'notes': _notes.text.trim(),
    };
    final repo = ref.read(workRepositoryProvider);
    try {
      if (widget.row == null) {
        await repo.create('schedules', body);
      } else {
        final saved = await repo.patch('schedules', widget.row!, body);
        if (saved.queued && mounted) {
          ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(AppLocalizations.of(context).savedOffline)));
        }
      }
      ref.invalidate(workListProvider('schedules'));
      if (mounted) Navigator.pop(context, true);
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final ml = MaterialLocalizations.of(context);
    return Scaffold(
      appBar: AppBar(
        title: Text(widget.row == null ? l.newSchedule : l.editSchedule),
        actions: [TextButton(key: const Key('schedule-save'), onPressed: _saving ? null : _save, child: Text(l.save))],
      ),
      body: ContentWidth(
        child: ListView(
          key: const Key('schedule-form'),
          padding: const EdgeInsets.all(Tokens.md),
          children: [
            TextField(
              key: const Key('schedule-title'),
              controller: _title,
              decoration: InputDecoration(labelText: l.taskTitle),
            ),
            LookupDropdown(
              key: const Key('schedule-type'),
              list: 'activity_type',
              label: l.activityType,
              value: _j['type'] as String?,
              onChanged: (v) => setState(() => _j['type'] = v),
            ),
            if (widget.row == null)
              DropdownButtonFormField<PlaceOption>(
                key: const Key('schedule-place'),
                isExpanded: true,
                initialValue: _place,
                decoration: InputDecoration(labelText: l.place),
                items: [
                  for (final p in _places)
                    DropdownMenuItem(
                      value: p,
                      child: Text(p.label, overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => setState(() => _place = v),
              ),
            DropdownButtonFormField<String>(
              isExpanded: true,
              initialValue: _j['priority'] as String? ?? 'normal',
              decoration: InputDecoration(labelText: l.priority),
              items: [for (final p in priorities) DropdownMenuItem(value: p, child: Text(priorityLabel(l, p)))],
              onChanged: (v) => setState(() => _j['priority'] = v),
            ),
            if (ref.watch(canProvider('tasks_assign.create')))
              MemberDropdown(
                value: _j['assignee_id'] as String?,
                onChanged: (v) => setState(() => _j['assignee_id'] = v),
              ),
            const SizedBox(height: Tokens.md),
            Text(l.repeats, style: Theme.of(context).textTheme.titleSmall),
            Wrap(
              spacing: Tokens.sm,
              children: [
                for (final (f, label) in [
                  ('daily', l.everyDay),
                  ('every_n_days', l.everyFewDays),
                  ('weekly', l.weekly),
                ])
                  ChoiceChip(
                    key: Key('schedule-freq-$f'),
                    label: Text(label),
                    selected: _freq == f,
                    onSelected: (_) => setState(() => _freq = f),
                  ),
              ],
            ),
            if (_freq != 'daily')
              Row(
                children: [
                  Expanded(child: Text(_freq == 'weekly' ? l.everyNWeeks(_interval) : l.everyNDays(_interval))),
                  IconButton(
                    tooltip: l.less,
                    onPressed: _interval > 1 ? () => setState(() => _interval--) : null,
                    icon: const Icon(Icons.remove),
                  ),
                  IconButton(
                    key: const Key('schedule-interval-up'),
                    tooltip: l.more,
                    onPressed: _interval < 365 ? () => setState(() => _interval++) : null,
                    icon: const Icon(Icons.add),
                  ),
                ],
              ),
            if (_freq == 'weekly')
              Wrap(
                spacing: Tokens.xs,
                children: [
                  for (var d = 1; d <= 7; d++)
                    FilterChip(
                      key: Key('schedule-day-$d'),
                      label: Text(ml.narrowWeekdays[d % 7]),
                      selected: _days.contains(d),
                      onSelected: (v) => setState(() => v ? _days.add(d) : _days.remove(d)),
                    ),
                ],
              ),
            DateTile(
              label: l.firstRun,
              value: DateTime.tryParse(_j['next_run'] as String? ?? ''),
              onPick: (d) => setState(() => _j['next_run'] = ymd(d)),
            ),
            DateTile(
              label: l.until,
              value: DateTime.tryParse(_j['until_date'] as String? ?? ''),
              onPick: (d) => setState(() => _j['until_date'] = ymd(d)),
              onClear: () => setState(() => _j['until_date'] = null),
            ),
            SwitchListTile(
              key: const Key('schedule-active'),
              contentPadding: EdgeInsets.zero,
              title: Text(l.activeLabel),
              value: _j['active'] as bool? ?? true,
              onChanged: (v) => setState(() => _j['active'] = v),
            ),
            TextField(
              controller: _notes,
              maxLines: 3,
              decoration: InputDecoration(labelText: l.notesNoNames),
            ),
            if (_freq == 'weekly' && _days.isEmpty) Text(l.weeklyNoDays, style: Theme.of(context).textTheme.bodySmall),
          ],
        ),
      ),
    );
  }
}
