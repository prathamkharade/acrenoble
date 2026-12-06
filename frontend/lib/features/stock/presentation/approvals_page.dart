import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/stock_controllers.dart';
import '../data/stock_repository.dart';

/// More → Approvals: requests waiting for me (RULES §2). The server decides who may
/// decide; this list only shows rows with can_decide.
class ApprovalsPage extends ConsumerWidget {
  const ApprovalsPage({super.key});

  static const path = '/v1/approvals';

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final state = ref.watch(stockListProvider(path));
    final ctrl = ref.read(stockListProvider(path).notifier);
    Future<void> decide(StockRow r, bool approve) async {
      try {
        await ref.read(stockRepositoryProvider).decide(r.id, approve: approve);
      } catch (e) {
        if (context.mounted) {
          ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
        }
      }
      await ctrl.refresh();
      ref.invalidate(stockListProvider('/v1/purchases'));
    }

    return Scaffold(
      appBar: AppBar(title: Text(l.approvals)),
      body: ContentWidth(
        child: PagedListView<StockRow>(
          state: state,
          onRefresh: ctrl.refresh,
          onLoadMore: ctrl.loadMore,
          empty: EmptyState(icon: Icons.verified_outlined, title: l.noApprovals),
          itemBuilder: (c, r) {
            final amount = r.json['amount'] as num?;
            return Card(
              child: Padding(
                padding: const EdgeInsets.all(8),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.start,
                  children: [
                    ListTile(
                      leading: const Icon(Icons.pending_actions_outlined),
                      title: Text(r.json['summary'] as String? ?? r.json['kind'] as String? ?? ''),
                      subtitle: Text(
                        [
                          l.requestedBy(r.json['requester_name'] as String? ?? ''),
                          if (amount != null) amount.toStringAsFixed(2),
                        ].join(' · '),
                      ),
                    ),
                    OverflowBar(
                      alignment: MainAxisAlignment.end,
                      spacing: 8,
                      children: [
                        OutlinedButton(onPressed: () => decide(r, false), child: Text(l.reject)),
                        FilledButton(
                          key: Key('approve-${r.id}'),
                          onPressed: () => decide(r, true),
                          child: Text(l.approve),
                        ),
                      ],
                    ),
                  ],
                ),
              ),
            );
          },
        ),
      ),
    );
  }
}
