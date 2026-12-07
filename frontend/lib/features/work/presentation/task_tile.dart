import 'package:material_ui/material_ui.dart';

import '../../../l10n/gen/app_localizations.dart';
import '../data/work_repository.dart';
import 'work_labels.dart';

/// One task row: title, due date, priority and status in words + icons (never colour alone).
class TaskTile extends StatelessWidget {
  const TaskTile({super.key, required this.row, this.onDone, this.onTap, this.trailing});
  final WorkRow row;
  final VoidCallback? onDone, onTap;
  final Widget? trailing; // replaces the done button (board: "Move to")

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final scheme = Theme.of(context).colorScheme;
    final due = row.dueAt;
    final parts = [
      if (due != null) MaterialLocalizations.of(context).formatMediumDate(due),
      priorityLabel(l, row.priority),
      statusLabel(l, row.status),
      if (row.pending) l.waitingToSync,
    ];
    return Card(
      child: ListTile(
        key: Key('task-${row.id}'),
        leading: Icon(
          row.overdue
              ? Icons.warning_amber_rounded
              : (row.priority == 'urgent' ? Icons.priority_high : Icons.task_alt_outlined),
          color: row.overdue ? scheme.error : null,
          semanticLabel: row.overdue ? l.overdue : null,
        ),
        title: Text(row.title.isEmpty ? '—' : row.title),
        subtitle: Text(parts.join(' · ')),
        trailing: trailing ?? (onDone == null || !row.isOpen || row.pending
            ? (row.pending ? const Icon(Icons.cloud_upload_outlined) : null)
            : IconButton(
                key: Key('done-${row.id}'),
                tooltip: l.markDone,
                icon: const Icon(Icons.check_circle_outline),
                onPressed: onDone,
              )),
      ),
    );
  }
}
