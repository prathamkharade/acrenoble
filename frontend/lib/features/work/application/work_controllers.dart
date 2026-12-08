import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/pagination/paged.dart';
import '../data/work_repository.dart';

/// Today tab: overdue and due-today tasks for me and my team.
class TodayController extends AsyncNotifier<TodayData> {
  @override
  Future<TodayData> build() => _load();

  Future<void> refresh() async {
    state = await AsyncValue.guard(_load);
  }

  /// Server Today + tasks made on this device and not yet synced (TODO 18), placed by their due date.
  Future<TodayData> _load() async {
    final repo = ref.read(workRepositoryProvider);
    final today = await repo.today();
    List<WorkRow> pending;
    try {
      pending = repo.localPending('activities');
    } catch (_) {
      pending = const []; // no local store (tests, storage unavailable)
    }
    return withPending(today, pending, DateTime.now());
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

/// Adds offline-created open tasks to [d]: due before today -> overdue, due today (or no due date) -> due today.
TodayData withPending(TodayData d, List<WorkRow> pending, DateTime now) {
  final known = {for (final r in [...d.overdue, ...d.dueToday]) r.id};
  final start = DateTime(now.year, now.month, now.day), end = start.add(const Duration(days: 1));
  final over = <WorkRow>[], today = <WorkRow>[];
  for (final r in pending) {
    if (known.contains(r.id) || !r.isOpen) continue;
    final due = r.dueAt;
    if (due == null || (!due.isBefore(start) && due.isBefore(end))) {
      today.add(r);
    } else if (due.isBefore(start)) {
      over.add(r);
    }
  }
  if (over.isEmpty && today.isEmpty) return d;
  return TodayData(
    date: d.date,
    overdue: [...over, ...d.overdue],
    dueToday: [...today, ...d.dueToday],
    openObservations: d.openObservations,
    fromCache: d.fromCache,
  );
}

final todayProvider = AsyncNotifierProvider<TodayController, TodayData>(TodayController.new);

/// A list of one work table (activities, observations, crop_batches).
class WorkListController extends PagedNotifier<WorkRow> {
  WorkListController(this.table);
  final String table;

  @override
  ListQuery get initialQuery => switch (table) {
    'activities' => const ListQuery(sort: 'due_at', filters: {'status][in': 'todo,in_progress,blocked'}),
    'observations' || 'animal_events' || 'production_records' => const ListQuery(sort: '-date'),
    'schedules' => const ListQuery(sort: 'next_run'),
    'animals' => const ListQuery(sort: 'tag', filters: {'status][in': 'active,dry,pregnant,missing'}),
    'animal_groups' => const ListQuery(sort: 'name', filters: {'open': 'true'}),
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
