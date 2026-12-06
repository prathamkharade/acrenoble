import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/work_controllers.dart';
import '../data/work_repository.dart';
import 'record_sheet.dart';
import 'spray.dart';
import 'task_tile.dart';
import 'work_labels.dart';

/// Work tab: open tasks, scouting observations and crop batches (APP.md Screens).
class WorkPage extends ConsumerWidget {
  const WorkPage({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final canDone = ref.watch(canProvider('activities.edit'));
    final canRecord = ref.watch(canProvider('activities.create')) || ref.watch(canProvider('observations.create'));
    return DefaultTabController(
      length: 3,
      child: Scaffold(
        appBar: AppBar(
          title: Text(l.work),
          bottom: TabBar(
            tabs: [
              Tab(text: l.tasks),
              Tab(text: l.observations),
              Tab(text: l.cropBatches),
            ],
          ),
        ),
        floatingActionButton: !canRecord
            ? null
            : AdaptiveFab(key: const Key('work-record'), onPressed: () => showRecordSheet(context, ref), icon: Icons.add, label: l.record),
        body: TabBarView(
          children: [
            _WorkList(
              table: 'activities',
              empty: EmptyState(icon: Icons.task_alt_outlined, title: l.noTasks),
              item: (c, r) => TaskTile(
                row: r,
                onDone: !canDone
                    ? null
                    : () async {
                        final changes = await doneChanges(c, r);
                        if (changes == null) return;
                        try {
                          await ref.read(workRepositoryProvider).update('activities', r, changes);
                        } catch (e) {
                          if (c.mounted) {
                            ScaffoldMessenger.of(c).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
                          }
                        }
                        await ref.read(workListProvider('activities').notifier).refresh();
                        ref.invalidate(todayProvider);
                      },
              ),
            ),
            _WorkList(
              table: 'observations',
              empty: EmptyState(icon: Icons.bug_report_outlined, title: l.noObservations),
              item: (c, r) => Card(
                child: ListTile(
                  leading: const Icon(Icons.bug_report_outlined),
                  title: Text(kindLabel(l, r.kind ?? 'pest')),
                  subtitle: Text(
                    [r.json['date'] ?? '', if (r.json['severity'] != null) '${l.severity}: ${r.json['severity']}', if (r.pending) l.waitingToSync].join(' · '),
                  ),
                ),
              ),
            ),
            _WorkList(
              table: 'crop_batches',
              empty: EmptyState(icon: Icons.grass_outlined, title: l.noBatches),
              item: (c, r) => Card(
                child: ListTile(
                  leading: const Icon(Icons.grass_outlined),
                  title: Text(r.title.isEmpty ? '—' : r.title),
                  subtitle: Text('${r.json['start_date'] ?? ''} · ${r.status}'),
                ),
              ),
            ),
          ],
        ),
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
