import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/pagination/paged.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../application/work_controllers.dart';
import '../data/work_repository.dart';
import 'task_tile.dart';
import 'work_fields.dart';
import 'work_labels.dart';

/// Board view of open tasks (TODO 17): one column per status; "Move to" changes the status (Outbox, offline-safe).
class TaskBoard extends ConsumerWidget {
  const TaskBoard({super.key, required this.canEdit});
  final bool canEdit;

  static const columns = ['todo', 'in_progress', 'blocked'];

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final state = ref.watch(workListProvider('activities'));
    final ctrl = ref.read(workListProvider('activities').notifier);
    final width = MediaQuery.sizeOf(context).width;
    final colWidth = width < 600 ? width * 0.85 : 320.0;
    return RefreshIndicator(
      onRefresh: ctrl.refresh,
      child: ListView(
        scrollDirection: Axis.horizontal,
        padding: const EdgeInsets.all(Tokens.sm),
        children: [
          for (final status in columns)
            SizedBox(
              width: colWidth,
              child: Card(
                key: Key('board-$status'),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [
                    Padding(
                      padding: const EdgeInsets.all(Tokens.sm),
                      child: Text(
                        '${statusLabel(l, status)} (${state.items.where((r) => r.status == status).length})',
                        style: Theme.of(context).textTheme.titleSmall,
                      ),
                    ),
                    Expanded(
                      child: ListView(
                        children: [
                          for (final r in state.items.where((r) => r.status == status))
                            TaskTile(
                              row: r,
                              onTap: r.pending ? null : () => context.push('/work/task/${r.id}'),
                              trailing: !canEdit || r.pending
                                  ? null
                                  : PopupMenuButton<String>(
                                      key: Key('board-move-${r.id}'),
                                      tooltip: l.moveTo,
                                      onSelected: (to) async {
                                        try {
                                          await ref.read(workRepositoryProvider).update('activities', r, {
                                            'status': to,
                                          });
                                        } catch (e) {
                                          if (context.mounted) {
                                            ScaffoldMessenger.of(
                                              context,
                                            ).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
                                          }
                                        }
                                        await ctrl.refresh();
                                        ref.invalidate(todayProvider);
                                      },
                                      itemBuilder: (_) => [
                                        for (final to in [...columns, 'done'])
                                          if (to != status) PopupMenuItem(value: to, child: Text(statusLabel(l, to))),
                                      ],
                                    ),
                            ),
                          if (state.hasMore && status == columns.first)
                            TextButton(onPressed: ctrl.loadMore, child: Text(l.loadMore)),
                        ],
                      ),
                    ),
                  ],
                ),
              ),
            ),
        ],
      ),
    );
  }
}

/// Tasks due in one month (any status), for the calendar.
final monthTasksProvider = FutureProvider.autoDispose.family<List<WorkRow>, DateTime>((ref, month) async {
  final from = DateTime(month.year, month.month).toUtc().toIso8601String();
  final to = DateTime(month.year, month.month + 1).toUtc().toIso8601String();
  final page = await ref
      .read(workRepositoryProvider)
      .list(
        'activities',
        ListQuery(sort: 'due_at', limit: 100, filters: {'due_at][gte': from, 'due_at][lt': to}),
        null,
      );
  return page.items;
});

/// Month calendar of tasks by due date (TODO 17). Each day shows how many tasks are due (number, not colour).
class TaskCalendar extends ConsumerStatefulWidget {
  const TaskCalendar({super.key});
  @override
  ConsumerState<TaskCalendar> createState() => _TaskCalendarState();
}

class _TaskCalendarState extends ConsumerState<TaskCalendar> {
  DateTime _month = DateTime(DateTime.now().year, DateTime.now().month);
  DateTime _day = DateTime.now();

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final ml = MaterialLocalizations.of(context);
    final scheme = Theme.of(context).colorScheme;
    final async = ref.watch(monthTasksProvider(_month));
    final tasks = async.value ?? const <WorkRow>[];
    final byDay = <String, List<WorkRow>>{};
    for (final t in tasks) {
      if (t.dueAt != null) byDay.putIfAbsent(ymd(t.dueAt!), () => []).add(t);
    }
    final first = DateTime(_month.year, _month.month);
    final lead = (first.weekday - ml.firstDayOfWeekIndex - 0) % 7; // weekday: Mon=1…Sun=7; index: Sun=0
    final days = DateUtils.getDaysInMonth(_month.year, _month.month);
    final today = ymd(DateTime.now());
    final picked = byDay[ymd(_day)] ?? const [];
    return ListView(
      padding: const EdgeInsets.all(Tokens.sm),
      children: [
        Row(
          children: [
            IconButton(
              tooltip: ml.previousMonthTooltip,
              onPressed: () => setState(() => _month = DateTime(_month.year, _month.month - 1)),
              icon: const Icon(Icons.chevron_left),
            ),
            Expanded(
              child: Text(
                ml.formatMonthYear(_month),
                textAlign: TextAlign.center,
                style: Theme.of(context).textTheme.titleMedium,
              ),
            ),
            IconButton(
              key: const Key('calendar-next'),
              tooltip: ml.nextMonthTooltip,
              onPressed: () => setState(() => _month = DateTime(_month.year, _month.month + 1)),
              icon: const Icon(Icons.chevron_right),
            ),
          ],
        ),
        if (async.isLoading) const LinearProgressIndicator(),
        if (async.hasError) Text(ApiException.from(async.error!).message),
        GridView.count(
          crossAxisCount: 7,
          shrinkWrap: true,
          physics: const NeverScrollableScrollPhysics(),
          childAspectRatio: 1,
          children: [
            for (var i = 0; i < 7; i++)
              Center(
                child: Text(
                  ml.narrowWeekdays[(i + ml.firstDayOfWeekIndex) % 7],
                  style: Theme.of(context).textTheme.labelSmall,
                ),
              ),
            for (var i = 0; i < lead; i++) const SizedBox.shrink(),
            for (var d = 1; d <= days; d++)
              Builder(
                builder: (context) {
                  final date = DateTime(_month.year, _month.month, d);
                  final key = ymd(date);
                  final n = byDay[key]?.length ?? 0;
                  final sel = key == ymd(_day);
                  return InkWell(
                    key: Key('calendar-day-$key'),
                    onTap: () => setState(() => _day = date),
                    child: Container(
                      margin: const EdgeInsets.all(2),
                      decoration: BoxDecoration(
                        color: sel ? scheme.primaryContainer : null,
                        border: key == today ? Border.all(color: scheme.primary) : null,
                        borderRadius: BorderRadius.circular(8),
                      ),
                      child: FittedBox(
                        fit: BoxFit.scaleDown,
                        child: Column(
                          mainAxisAlignment: MainAxisAlignment.center,
                          children: [
                            Text('$d'),
                            if (n > 0)
                              Text(
                                '$n',
                                style: Theme.of(context).textTheme.labelSmall?.copyWith(fontWeight: FontWeight.bold),
                              ),
                          ],
                        ),
                      ),
                    ),
                  );
                },
              ),
          ],
        ),
        const SizedBox(height: Tokens.sm),
        Text(ml.formatFullDate(_day), style: Theme.of(context).textTheme.titleSmall),
        if (picked.isEmpty) Padding(padding: const EdgeInsets.all(Tokens.sm), child: Text(l.nothingDue)),
        for (final r in picked) TaskTile(row: r, onTap: r.pending ? null : () => context.push('/work/task/${r.id}')),
        const SizedBox(height: 80),
      ],
    );
  }
}
