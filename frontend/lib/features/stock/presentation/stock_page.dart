import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../application/stock_controllers.dart';
import '../data/stock_repository.dart';
import 'stock_forms.dart';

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

/// More → Stock: items with balance and low-stock badge (tap → stores and ledger, move stock),
/// purchases (new / edit draft, submit, receive, cancel) and parties. Approval rules from the
/// app bar for roles with settings.edit.
class StockPage extends ConsumerStatefulWidget {
  const StockPage({super.key});

  @override
  ConsumerState<StockPage> createState() => _StockPageState();
}

enum _Tab { items, purchases, parties }

class _StockPageState extends ConsumerState<StockPage> with TickerProviderStateMixin {
  TabController? _tc;
  List<_Tab> _tabs = const [];

  @override
  void dispose() {
    _tc?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final tabs = [
      _Tab.items,
      if (ref.watch(canProvider('purchases.view'))) _Tab.purchases,
      if (ref.watch(canProvider('parties.view'))) _Tab.parties,
    ];
    if (_tc == null || tabs.length != _tabs.length) {
      _tc?.dispose();
      _tc = TabController(length: tabs.length, vsync: this)..addListener(() => setState(() {}));
      _tabs = tabs;
    }
    final current = tabs[_tc!.index.clamp(0, tabs.length - 1)];
    final fab = switch (current) {
      _Tab.items when ref.watch(canProvider('stock.create')) => AdaptiveFab(
        key: const Key('stock-add-item'),
        onPressed: () => _addItem(context, ref),
        icon: Icons.add,
        label: l.addItem,
      ),
      _Tab.purchases when ref.watch(canProvider('purchases.create')) => AdaptiveFab(
        key: const Key('stock-new-purchase'),
        onPressed: _newPurchase,
        icon: Icons.add_shopping_cart,
        label: l.newPurchase,
      ),
      _Tab.parties when ref.watch(canProvider('parties.create')) => AdaptiveFab(
        key: const Key('stock-add-party'),
        onPressed: () => _party(null),
        icon: Icons.person_add_alt,
        label: l.addParty,
      ),
      _ => null,
    };
    return Scaffold(
      appBar: AppBar(
        title: Text(l.stock),
        actions: [
          if (ref.watch(canProvider('settings.edit')))
            IconButton(
              key: const Key('stock-rules'),
              tooltip: l.approvalRules,
              icon: const Icon(Icons.rule),
              onPressed: () => context.go('/settings/stock/rules'),
            ),
        ],
        bottom: TabBar(
          controller: _tc,
          isScrollable: tabs.length > 2,
          tabs: [
            for (final t in tabs)
              Tab(
                text: switch (t) {
                  _Tab.items => l.items,
                  _Tab.purchases => l.purchases,
                  _Tab.parties => l.parties,
                },
              ),
          ],
        ),
      ),
      floatingActionButton: fab,
      body: TabBarView(
        controller: _tc,
        children: [
          for (final t in tabs)
            switch (t) {
              _Tab.items => _StockList(
                path: '/v1/items',
                empty: EmptyState(icon: Icons.inventory_2_outlined, title: l.noItems),
                item: (c, r) => Card(
                  child: ListTile(
                    key: Key('item-${r.id}'),
                    leading: const Icon(Icons.inventory_2_outlined),
                    title: Text(r.name),
                    subtitle: Text(l.inStock(_qty(r.balance), r.unit)),
                    // Low stock: icon + text, never colour alone (RULES §14).
                    trailing: r.low
                        ? Chip(avatar: const Icon(Icons.warning_amber_rounded, size: 18), label: Text(l.lowStock))
                        : const Icon(Icons.chevron_right),
                    onTap: () => context.go('/settings/stock/item/${r.id}?name=${Uri.encodeComponent(r.name)}'),
                  ),
                ),
              ),
              _Tab.purchases => _StockList(
                path: '/v1/purchases',
                empty: EmptyState(icon: Icons.receipt_long_outlined, title: l.noPurchases),
                item: (c, r) => _PurchaseTile(row: r, onEdit: () => _editPurchase(r.id)),
              ),
              _Tab.parties => _StockList(
                path: '/v1/parties',
                empty: EmptyState(icon: Icons.storefront_outlined, title: l.noParties),
                item: (c, r) => Card(
                  child: ListTile(
                    key: Key('party-${r.id}'),
                    leading: const Icon(Icons.storefront_outlined),
                    title: Text(r.name),
                    subtitle: Text(
                      [
                        partyKindLabel(l, r.json['kind'] as String? ?? ''),
                        if ((r.json['contact_name'] as String? ?? '').isNotEmpty) r.json['contact_name'],
                      ].join(' · '),
                    ),
                    trailing: ref.watch(canProvider('parties.edit')) ? const Icon(Icons.edit_outlined) : null,
                    onTap: ref.watch(canProvider('parties.edit')) ? () => _party(r) : null,
                  ),
                ),
              ),
            },
        ],
      ),
    );
  }

  Future<void> _newPurchase() async {
    final saved = await context.push<bool>('/settings/stock/purchase');
    if (saved == true && mounted) await ref.read(stockListProvider('/v1/purchases').notifier).refresh();
  }

  Future<void> _editPurchase(String id) async {
    final saved = await context.push<bool>('/settings/stock/purchase?id=$id');
    if (saved == true && mounted) await ref.read(stockListProvider('/v1/purchases').notifier).refresh();
  }

  Future<void> _party(StockRow? r) async {
    final row = await showPartyForm(context, ref, party: r);
    if (row != null && mounted) await ref.read(stockListProvider('/v1/parties').notifier).refresh();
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
                  for (final u in itemUnits) DropdownMenuItem(value: u, child: Text(u)),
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
  const _PurchaseTile({required this.row, required this.onEdit});
  final StockRow row;
  final VoidCallback onEdit;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final r = row;
    final canReceive = ref.watch(canProvider('purchases.edit')) || ref.watch(canProvider('stock.create'));
    final canSubmit = ref.watch(canProvider('purchases.create'));
    final repo = ref.read(stockRepositoryProvider);
    Future<void> act(Future<StockRow?> Function() f) async {
      try {
        if (await f() == null && context.mounted) showSavedOffline(context);
      } catch (e) {
        if (context.mounted) _snack(context, e);
      }
      await ref.read(stockListProvider('/v1/purchases').notifier).refresh();
      ref.invalidate(stockListProvider('/v1/items'));
    }

    final lines = (r.json['lines'] as List? ?? const []).length;
    final editable = (r.status == 'draft' || r.status == 'rejected' || r.status == 'pending') &&
        ref.watch(canProvider('purchases.edit'));
    return Card(
      child: ListTile(
        onTap: editable ? onEdit : null,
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
