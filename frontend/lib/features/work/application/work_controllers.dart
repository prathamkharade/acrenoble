import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/pagination/paged.dart';
import '../data/work_repository.dart';

/// Today tab: overdue and due-today tasks for me and my team.
class TodayController extends AsyncNotifier<TodayData> {
  @override
  Future<TodayData> build() => ref.read(workRepositoryProvider).today();

  Future<void> refresh() async {
    state = await AsyncValue.guard(() => ref.read(workRepositoryProvider).today());
  }

  /// Tick a task done. Optimistic: the row leaves the list at once; offline it is queued.
  Future<void> markDone(WorkRow row, [Map<String, dynamic> changes = const {'status': 'done'}]) async {
    final cur = state.value;
    if (cur != null) {
      state = AsyncData(
        TodayData(
          date: cur.date,
          overdue: [
            for (final r in cur.overdue)
              if (r.id != row.id) r,
          ],
          dueToday: [
            for (final r in cur.dueToday)
              if (r.id != row.id) r,
          ],
          openObservations: cur.openObservations,
          fromCache: cur.fromCache,
        ),
      );
    }
    try {
      await ref.read(workRepositoryProvider).update('activities', row, changes);
      ref.invalidate(workListProvider('activities')); // the Work tab shows open tasks: reload it
    } catch (_) {
      await refresh(); // put the task back (e.g. 403 or a version conflict)
      rethrow;
    }
  }
}

final todayProvider = AsyncNotifierProvider<TodayController, TodayData>(TodayController.new);

/// A list of one work table (activities, observations, crop_batches).
class WorkListController extends PagedNotifier<WorkRow> {
  WorkListController(this.table);
  final String table;

  @override
  ListQuery get initialQuery => switch (table) {
    'activities' => const ListQuery(sort: 'due_at', filters: {'status][in': 'todo,in_progress,blocked'}),
    'observations' => const ListQuery(sort: '-date'),
    _ => const ListQuery(sort: '-start_date'),
  };

  @override
  Future<PageData<WorkRow>> fetch(ListQuery query, String? cursor) => ref.read(workRepositoryProvider).list(table, query, cursor);

  Future<WorkRow> record(Map<String, dynamic> body) async {
    final r = await ref.read(workRepositoryProvider).record(table, body);
    upsertLocal(r, (a, b) => a.id == b.id);
    // The first load may have started before this save reached the server and would then
    // overwrite the row added above: reload once the save is done (offline rows are merged in).
    unawaited(refresh());
    return r;
  }
}

final workListProvider = NotifierProvider.family<WorkListController, PagedState<WorkRow>, String>(WorkListController.new);
