import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/stock_controllers.dart';
import '../data/stock_repository.dart';

String purchaseStatusLabel(AppLocalizations l, String s) => switch (s) {
  'draft' => l.purchaseStatus_draft,
  'pending' => l.purchaseStatus_pending,
  'approved' => l.purchaseStatus_approved,
  'ordered' => l.purchaseStatus_ordered,
  'received' => l.purchaseStatus_received,
  'paid' => l.purchaseStatus_paid,
  'cancelled' => l.purchaseStatus_cancelled,
  'rejected' => l.purchaseStatus_rejected,
  _ => s,
};

String _qty(num? n) => n == null ? '0' : (n == n.roundToDouble() ? n.toInt().toString() : n.toStringAsFixed(2));

/// More → Stock: items with balance and low-stock badge, purchases with submit/receive.
class StockPage extends ConsumerWidget {
  const StockPage({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final canPurchases = ref.watch(canProvider('purchases.view'));
    final canAdd = ref.watch(canProvider('stock.create'));
    return DefaultTabController(
      length: canPurchases ? 2 : 1,
      child: Scaffold(
        appBar: AppBar(
          title: Text(l.stock),
          bottom: TabBar(
            tabs: [
              Tab(text: l.items),
              if (canPurchases) Tab(text: l.purchases),
            ],
          ),
        ),
        floatingActionButton: !canAdd
            ? null
            : AdaptiveFab(key: const Key('stock-add-item'), onPressed: () => _addItem(context, ref), icon: Icons.add, label: l.addItem),
        body: TabBarView(
          children: [
            _StockList(
              path: '/v1/items',
              empty: EmptyState(icon: Icons.inventory_2_outlined, title: l.noItems),
              item: (c, r) => Card(
                child: ListTile(
                  leading: const Icon(Icons.inventory_2_outlined),
                  title: Text(r.name),
                  subtitle: Text(l.inStock(_qty(r.balance), r.unit)),
                  // Low stock: icon + text, never colour alone (RULES §14).
                  trailing: r.low
                      ? Chip(avatar: const Icon(Icons.warning_amber_rounded, size: 18), label: Text(l.lowStock))
                      : null,
                ),
              ),
            ),
            if (canPurchases)
              _StockList(
                path: '/v1/purchases',
                empty: EmptyState(icon: Icons.receipt_long_outlined, title: l.noPurchases),
                item: (c, r) => _PurchaseTile(row: r),
              ),
          ],
        ),
      ),
    );
  }

  Future<void> _addItem(BuildContext context, WidgetRef ref) async {
    final l = AppLocalizations.of(context);
    final repo = ref.read(stockRepositoryProvider);
    final lang = Localizations.localeOf(context).languageCode;
    List<LookupOption> cats;
    try {
      cats = await repo.categories(lang);
    } catch (e) {
      if (context.mounted) _snack(context, e);
      return;
    }
    if (!context.mounted) return;
    final name = TextEditingController();
    String? cat;
    var unit = 'kg';
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => StatefulBuilder(
        builder: (dc, set) => AlertDialog(
          title: Text(l.addItem),
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              TextField(
                key: const Key('item-name'),
                controller: name,
                decoration: InputDecoration(labelText: l.name),
              ),
              DropdownButtonFormField<String>(
                isExpanded: true,
                key: const Key('item-category'),
                initialValue: cat,
                decoration: InputDecoration(labelText: l.category),
                items: [for (final c in cats) DropdownMenuItem(value: c.id, child: Text(c.label, overflow: TextOverflow.ellipsis))],
                onChanged: (v) => set(() => cat = v),
              ),
              DropdownButtonFormField<String>(
                initialValue: unit,
                decoration: InputDecoration(labelText: l.unit),
                items: [
                  for (final u in const ['kg', 'g', 'l', 'ml', 'nos']) DropdownMenuItem(value: u, child: Text(u)),
                ],
                onChanged: (v) => set(() => unit = v ?? unit),
              ),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(key: const Key('item-save'), onPressed: () => Navigator.of(dc).pop(true), child: Text(l.save)),
          ],
        ),
      ),
    );
    if (ok != true || !context.mounted) return;
    try {
      await repo.createItem({'name': name.text.trim(), 'category': ?cat, 'unit': unit});
      await ref.read(stockListProvider('/v1/items').notifier).refresh();
    } catch (e) {
      if (context.mounted) _snack(context, e);
    }
  }
}

void _snack(BuildContext context, Object e) =>
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));

class _PurchaseTile extends ConsumerWidget {
  const _PurchaseTile({required this.row});
  final StockRow row;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final r = row;
    final canReceive = ref.watch(canProvider('purchases.edit')) || ref.watch(canProvider('stock.create'));
    final canSubmit = ref.watch(canProvider('purchases.create'));
    final repo = ref.read(stockRepositoryProvider);
    Future<void> act(Future<StockRow> Function() f) async {
      try {
        await f();
      } catch (e) {
        if (context.mounted) _snack(context, e);
      }
      await ref.read(stockListProvider('/v1/purchases').notifier).refresh();
      ref.invalidate(stockListProvider('/v1/items'));
    }

    final lines = (r.json['lines'] as List? ?? const []).length;
    return Card(
      child: ListTile(
        leading: const Icon(Icons.receipt_long_outlined),
        title: Text((r.json['party_name'] as String?) ?? '—'),
        subtitle: Text(
          [
            r.json['date'] ?? '',
            purchaseStatusLabel(l, r.status),
            '$lines ${l.items.toLowerCase()}',
            if (r.total != null) _qty(r.total),
          ].join(' · '),
        ),
        trailing: switch (r.status) {
          'approved' || 'ordered' when canReceive => TextButton(
            key: Key('receive-${r.id}'),
            onPressed: () => act(() => repo.receive(r.id)),
            child: Text(l.receive),
          ),
          'draft' ||
          'rejected' when canSubmit => TextButton(onPressed: () => act(() => repo.submit(r.id)), child: Text(l.submit)),
          _ => null,
        },
      ),
    );
  }
}

class _StockList extends ConsumerWidget {
  const _StockList({required this.path, required this.empty, required this.item});
  final String path;
  final Widget empty;
  final Widget Function(BuildContext, StockRow) item;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(stockListProvider(path));
    final ctrl = ref.read(stockListProvider(path).notifier);
    return ContentWidth(
      child: PagedListView<StockRow>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        header: path == '/v1/items'
            ? SearchFilterBar(
                hint: AppLocalizations.of(context).search,
                onSearch: (q) =>
                    ctrl.setQuery(state.query.copyWith(q: q, sort: q.isEmpty ? ctrl.initialQuery.sort : 'relevance')),
              )
            : null,
        empty: empty,
        itemBuilder: item,
      ),
    );
  }
}
