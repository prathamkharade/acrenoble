import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/work_controllers.dart';
import '../data/work_repository.dart';
import 'batch_page.dart';
import 'record_sheet.dart';
import 'schedule_form.dart';
import 'spray.dart';
import 'task_tile.dart';
import 'task_views.dart';
import 'work_labels.dart';

enum TaskView { list, board, calendar }

/// Work tab: tasks (list / board / calendar), scouting observations, crop batches and schedules (APP.md Screens).
class WorkPage extends ConsumerStatefulWidget {
  const WorkPage({super.key});
  @override
  ConsumerState<WorkPage> createState() => _WorkPageState();
}

class _WorkPageState extends ConsumerState<WorkPage> with TickerProviderStateMixin {
  late final TabController _tc = TabController(length: 4, vsync: this)..addListener(() => setState(() {}));
  TaskView _view = TaskView.list;

  @override
  void dispose() {
    _tc.dispose();
    super.dispose();
  }

  Future<void> _done(BuildContext c, WorkRow r) async {
    final changes = await doneChanges(c, r);
    if (changes == null) return;
    try {
      await ref.read(workRepositoryProvider).update('activities', r, changes);
    } catch (e) {
      if (c.mounted) ScaffoldMessenger.of(c).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    }
    await ref.read(workListProvider('activities').notifier).refresh();
    ref.invalidate(todayProvider);
  }

  Widget? _fab(AppLocalizations l) {
    final canRecord = ref.watch(canProvider('activities.create')) || ref.watch(canProvider('observations.create'));
    return switch (_tc.index) {
      2 when ref.watch(canProvider('crops.create')) => AdaptiveFab(
        key: const Key('work-new-batch'),
        onPressed: () => Navigator.of(context).push(MaterialPageRoute<void>(builder: (_) => const BatchForm(), fullscreenDialog: true)),
        icon: Icons.add,
        label: l.newBatch,
      ),
      3 when ref.watch(canProvider('activities.create')) => AdaptiveFab(
        key: const Key('work-new-schedule'),
        onPressed: () => Navigator.of(context).push(MaterialPageRoute<void>(builder: (_) => const ScheduleForm(), fullscreenDialog: true)),
        icon: Icons.add,
        label: l.newSchedule,
      ),
      0 || 1 when canRecord => AdaptiveFab(
        key: const Key('work-record'),
        onPressed: () => showRecordSheet(context, ref),
        icon: Icons.add,
        label: l.record,
      ),
      _ => null,
    };
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final ml = MaterialLocalizations.of(context);
    final canDone = ref.watch(canProvider('activities.edit'));
    // Narrow phone or large text: icons only (each has a tooltip).
    final wide = MediaQuery.sizeOf(context).width / MediaQuery.textScalerOf(context).scale(1) >= 420;
    return Scaffold(
      appBar: AppBar(
        title: Text(l.work),
        bottom: TabBar(
          controller: _tc,
          isScrollable: true,
          tabAlignment: TabAlignment.start,
          tabs: [
            Tab(text: l.tasks),
            Tab(text: l.observations),
            Tab(text: l.cropBatches),
            Tab(key: const Key('tab-schedules'), text: l.schedules),
          ],
        ),
      ),
      floatingActionButton: _fab(l),
      body: TabBarView(
        controller: _tc,
        children: [
          Column(
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(Tokens.sm, Tokens.sm, Tokens.sm, 0),
                child: SegmentedButton<TaskView>(
                  key: const Key('task-view'),
                  showSelectedIcon: false,
                  segments: [
                    ButtonSegment(value: TaskView.list, icon: const Icon(Icons.list), tooltip: l.viewList, label: wide ? Text(l.viewList) : null),
                    ButtonSegment(value: TaskView.board, icon: const Icon(Icons.view_kanban_outlined), tooltip: l.viewBoard, label: wide ? Text(l.viewBoard) : null),
                    ButtonSegment(value: TaskView.calendar, icon: const Icon(Icons.calendar_month_outlined), tooltip: l.viewCalendar, label: wide ? Text(l.viewCalendar) : null),
                  ],
                  selected: {_view},
                  onSelectionChanged: (s) => setState(() => _view = s.first),
                ),
              ),
              Expanded(
                child: switch (_view) {
                  TaskView.board => TaskBoard(canEdit: canDone),
                  TaskView.calendar => const TaskCalendar(),
                  TaskView.list => _WorkList(
                    table: 'activities',
                    empty: EmptyState(icon: Icons.task_alt_outlined, title: l.noTasks),
                    item: (c, r) => TaskTile(
                      row: r,
                      onTap: r.pending ? null : () => c.push('/work/task/${r.id}'),
                      onDone: !canDone ? null : () => _done(c, r),
                    ),
                  ),
                },
              ),
            ],
          ),
          _WorkList(
            table: 'observations',
            empty: EmptyState(icon: Icons.bug_report_outlined, title: l.noObservations),
            item: (c, r) => Card(
              child: ListTile(
                key: Key('observation-${r.id}'),
                leading: const Icon(Icons.bug_report_outlined),
                title: Text(kindLabel(l, r.kind ?? 'pest')),
                subtitle: Text(
                  [r.json['date'] ?? '', if (r.json['severity'] != null) '${l.severity}: ${r.json['severity']}', if (r.pending) l.waitingToSync].join(' · '),
                ),
                onTap: r.pending ? null : () => c.push('/work/observation/${r.id}'),
              ),
            ),
          ),
          _WorkList(
            table: 'crop_batches',
            empty: EmptyState(icon: Icons.grass_outlined, title: l.noBatches),
            item: (c, r) => Card(
              child: ListTile(
                key: Key('batch-${r.id}'),
                leading: const Icon(Icons.grass_outlined),
                title: Text(r.title.isEmpty ? '—' : r.title),
                subtitle: Text('${r.json['start_date'] ?? ''} · ${batchStatusLabel(l, r.status)}'),
                onTap: () => c.push('/work/batch/${r.id}'),
              ),
            ),
          ),
          _WorkList(
            table: 'schedules',
            empty: EmptyState(icon: Icons.event_repeat_outlined, title: l.noSchedules, message: l.noSchedulesBody),
            item: (c, r) => Card(
              child: ListTile(
                key: Key('schedule-${r.id}'),
                leading: Icon(r.json['active'] == false ? Icons.pause_circle_outline : Icons.event_repeat_outlined),
                title: Text(r.title.isEmpty ? '—' : r.title),
                subtitle: Text(
                  [
                    ruleLabel(l, ml, (r.json['rrule'] as Map?)?.cast<String, dynamic>()),
                    if (r.json['next_run'] != null) l.nextRun('${r.json['next_run']}'),
                    if (r.json['active'] == false) l.paused,
                  ].join(' · '),
                ),
                onTap: !ref.watch(canProvider('activities.edit'))
                    ? null
                    : () => Navigator.of(c).push(MaterialPageRoute<void>(builder: (_) => ScheduleForm(row: r), fullscreenDialog: true)),
              ),
            ),
          ),
        ],
      ),
    );
  }
}

class _WorkList extends ConsumerWidget {
  const _WorkList({required this.table, required this.empty, required this.item});
  final String table;
  final Widget empty;
  final Widget Function(BuildContext, WorkRow) item;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(workListProvider(table));
    final ctrl = ref.read(workListProvider(table).notifier);
    return ContentWidth(
      child: PagedListView<WorkRow>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        header: SearchFilterBar(
          hint: AppLocalizations.of(context).search,
          onSearch: (q) => ctrl.setQuery(state.query.copyWith(q: q, sort: q.isEmpty ? ctrl.initialQuery.sort : 'relevance')),
        ),
        empty: empty,
        itemBuilder: item,
      ),
    );
  }
}
