import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth, EmptyState;
import '../application/work_controllers.dart';
import '../data/work_repository.dart';
import 'record_sheet.dart';
import 'spray.dart';
import 'task_tile.dart';

/// Today tab (APP.md Screens): overdue and due-today tasks for me and my team.
/// Kept in the main bundle: it is the first screen after sign-in.
class TodayPage extends ConsumerWidget {
  const TodayPage({super.key});

  static Future<void> _done(BuildContext context, TodayController ctrl, WorkRow r) async {
    final changes = await doneChanges(context, r);
    if (changes == null) return;
    try {
      await ctrl.markDone(r, changes);
    } catch (e) {
      if (context.mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
      }
    }
  }

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final t = Theme.of(context).textTheme;
    final today = ref.watch(todayProvider);
    final ctrl = ref.read(todayProvider.notifier);
    final canDone = ref.watch(canProvider('activities.edit'));
    final canRecord = ref.watch(canProvider('activities.create')) || ref.watch(canProvider('observations.create'));
    return Scaffold(
      appBar: AppBar(title: Text(l.today)),
      floatingActionButton: !canRecord
          ? null
          : AdaptiveFab(key: const Key('record'), onPressed: () => showRecordSheet(context, ref), icon: Icons.add, label: l.record),
      body: ContentWidth(
        child: RefreshIndicator(
          onRefresh: ctrl.refresh,
          child: today.when(
            loading: () => const Center(child: CircularProgressIndicator()),
            error: (e, _) => ListView(
              children: [EmptyState(icon: Icons.cloud_off_outlined, title: ApiException.from(e).message)],
            ),
            data: (d) => ListView(
              padding: const EdgeInsets.fromLTRB(Tokens.md, Tokens.md, Tokens.md, fabClearance),
              children: [
                if (d.fromCache)
                  Padding(
                    padding: const EdgeInsets.only(bottom: Tokens.sm),
                    child: Text(l.offlineData),
                  ),
                if (d.overdue.isEmpty && d.dueToday.isEmpty) EmptyState(icon: Icons.wb_sunny_outlined, title: l.nothingDue, message: l.nothingDueBody),
                if (d.overdue.isNotEmpty) ...[
                  Text('${l.overdue} (${d.overdue.length})', key: const Key('today-overdue'), style: t.titleMedium),
                  for (final r in d.overdue)
                    TaskTile(
                      row: r,
                      onTap: r.pending ? null : () => context.push('/work/task/${r.id}'),
                      onDone: canDone ? () => _done(context, ctrl, r) : null,
                    ),
                  const SizedBox(height: Tokens.md),
                ],
                if (d.dueToday.isNotEmpty) ...[
                  Text('${l.dueToday} (${d.dueToday.length})', style: t.titleMedium),
                  for (final r in d.dueToday)
                    TaskTile(
                      row: r,
                      onTap: r.pending ? null : () => context.push('/work/task/${r.id}'),
                      onDone: canDone ? () => _done(context, ctrl, r) : null,
                    ),
                ],
                if (d.openObservations != null && d.openObservations! > 0) ...[
                  const SizedBox(height: Tokens.md),
                  Card(
                    child: ListTile(leading: const Icon(Icons.bug_report_outlined), title: Text(l.openObservations(d.openObservations!))),
                  ),
                ],
                const SizedBox(height: 80),
              ],
            ),
          ),
        ),
      ),
    );
  }
}
