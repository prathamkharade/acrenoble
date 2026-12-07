import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../app/theme/app_theme.dart';
import '../../core/format/org_format.dart';
import '../../core/network/api_client.dart';
import '../../core/network/api_exception.dart';
import '../../l10n/gen/app_localizations.dart';
import '../../shared/widgets/paged_list_view.dart';

/// The farm's code and, when the owner asked to delete the farm, when it will be erased (`GET /v1/org`).
class FarmDeletionState {
  const FarmDeletionState({required this.code, this.purgeAt});
  final String code;
  final DateTime? purgeAt;
}

class FarmDeletionController extends AsyncNotifier<FarmDeletionState> {
  @override
  Future<FarmDeletionState> build() async {
    final r = await ref.read(dioProvider).get<Map<String, dynamic>>('/v1/org');
    return FarmDeletionState(
      code: r.data!['code'] as String,
      purgeAt: DateTime.tryParse(r.data!['deletion_purge_at'] as String? ?? '')?.toLocal(),
    );
  }

  Future<void> request(String confirm) async {
    await ref.read(dioProvider).post<void>('/v1/org/deletion', data: {'confirm': confirm});
    ref.invalidateSelf();
  }

  Future<void> cancel() async {
    await ref.read(dioProvider).delete<void>('/v1/org/deletion');
    ref.invalidateSelf();
  }
}

final farmDeletionProvider = AsyncNotifierProvider<FarmDeletionController, FarmDeletionState>(
  FarmDeletionController.new,
);

/// Owner only (Settings): delete the whole farm after a 30-day grace, or cancel a pending deletion.
class FarmDeletionTile extends ConsumerWidget {
  const FarmDeletionTile({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final error = Theme.of(context).colorScheme.error;
    final s = ref.watch(farmDeletionProvider).value;
    if (s == null) return const SizedBox.shrink();
    if (s.purgeAt != null) {
      final when = ref.watch(orgFormatProvider).value?.date(s.purgeAt!) ?? s.purgeAt!.toString().split(' ').first;
      return ListTile(
        key: const Key('farm-deletion-pending'),
        leading: Icon(Icons.warning_amber_outlined, color: error),
        title: Text(l.farmDeletionPending(when)),
        trailing: TextButton(
          key: const Key('farm-deletion-cancel'),
          onPressed: () async {
            try {
              await ref.read(farmDeletionProvider.notifier).cancel();
            } catch (e) {
              if (context.mounted) showError(context, ApiException.from(e).message);
            }
          },
          child: Text(l.cancelDeletion),
        ),
      );
    }
    return ListTile(
      key: const Key('farm-delete'),
      leading: Icon(Icons.delete_sweep_outlined, color: error),
      title: Text(l.deleteFarm, style: TextStyle(color: error)),
      onTap: () => _confirm(context, ref, s.code),
    );
  }

  Future<void> _confirm(BuildContext context, WidgetRef ref, String code) async {
    final typed = await showDialog<String>(
      context: context,
      builder: (_) => _ConfirmDialog(code: code),
    );
    if (typed == null) return;
    try {
      await ref.read(farmDeletionProvider.notifier).request(typed);
    } catch (e) {
      if (context.mounted) showError(context, ApiException.from(e).message);
    }
  }
}

/// Owns its text controller, so it is disposed only after the dialog has gone. Pops the typed code.
class _ConfirmDialog extends StatefulWidget {
  const _ConfirmDialog({required this.code});
  final String code;

  @override
  State<_ConfirmDialog> createState() => _ConfirmDialogState();
}

class _ConfirmDialogState extends State<_ConfirmDialog> {
  final _c = TextEditingController();

  @override
  void dispose() {
    _c.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final code = widget.code;
    return AlertDialog(
      title: Text(l.deleteFarm),
      content: SingleChildScrollView(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(l.deleteFarmBody(code)),
            const SizedBox(height: Tokens.md),
            TextField(
              key: const Key('farm-delete-code'),
              controller: _c,
              decoration: InputDecoration(hintText: code),
            ),
          ],
        ),
      ),
      actions: [
        TextButton(onPressed: () => Navigator.pop(context), child: Text(l.cancel)),
        ValueListenableBuilder(
          valueListenable: _c,
          builder: (_, v, _) => FilledButton(
            key: const Key('farm-delete-confirm'),
            style: FilledButton.styleFrom(backgroundColor: Theme.of(context).colorScheme.error),
            onPressed: v.text.trim().toLowerCase() == code.toLowerCase()
                ? () => Navigator.pop(context, v.text.trim())
                : null,
            child: Text(l.deleteFarm),
          ),
        ),
      ],
    );
  }
}
