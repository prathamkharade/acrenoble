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
import 'market_prices.dart';
import 'procurement_forms.dart';
import 'purchase_page.dart' show fmtQ;
import 'rfq_page.dart' show scoreText;
import 'stock_forms.dart';
import 'trip_labels.dart';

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

enum _Tab { items, requests, rfqs, purchases, trips, parties, prices }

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
      if (ref.watch(canProvider('purchases.view'))) ...[_Tab.requests, _Tab.rfqs, _Tab.purchases],
      if (ref.watch(canProvider('trips.view'))) _Tab.trips,
      if (ref.watch(canProvider('parties.view'))) _Tab.parties,
      if (ref.watch(canProvider('market.view'))) _Tab.prices, // M13-B6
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
      _Tab.requests when ref.watch(canProvider('purchases.create')) => AdaptiveFab(
        key: const Key('stock-new-request'),
        onPressed: () => _request(null),
        icon: Icons.playlist_add,
        label: l.pc_newRequest,
      ),
      _Tab.rfqs when ref.watch(canProvider('purchases.edit')) => AdaptiveFab(
        key: const Key('stock-new-rfq'),
        onPressed: () => _newRFQ(null),
        icon: Icons.request_quote_outlined,
        label: l.pc_newRFQ,
      ),
      _Tab.purchases when ref.watch(canProvider('purchases.create')) => AdaptiveFab(
        key: const Key('stock-new-purchase'),
        onPressed: _newPurchase,
        icon: Icons.add_shopping_cart,
        label: l.newPurchase,
      ),
      _Tab.trips when ref.watch(canProvider('trips.create')) => AdaptiveFab(
        key: const Key('stock-new-trip'),
        onPressed: _newTrip,
        icon: Icons.local_shipping_outlined,
        label: l.trip_new,
      ),
      _Tab.prices when ref.watch(canProvider('market.create')) => AdaptiveFab(
        key: const Key('price-add'),
        onPressed: () async {
          if (await showPriceForm(context, ref, null)) refreshPrices(ref);
        },
        icon: Icons.add_chart_outlined,
        label: l.mp_add,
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
          if (current == _Tab.prices && ref.watch(canProvider('market.create')))
            IconButton(
              key: const Key('price-import'),
              tooltip: l.mp_import,
              icon: const Icon(Icons.upload_file_outlined),
              onPressed: () async {
                if (await showPriceImport(context, ref)) refreshPrices(ref);
              },
            ),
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
                  _Tab.requests => l.pc_requests,
                  _Tab.rfqs => l.pc_rfqs,
                  _Tab.purchases => l.purchases,
                  _Tab.trips => l.trips,
                  _Tab.prices => l.mp_tab,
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
              _Tab.requests => _StockList(
                path: '/v1/purchase-requests',
                empty: EmptyState(icon: Icons.playlist_add_check, title: l.pc_noRequests),
                item: (c, r) => _RequestTile(row: r, onEdit: () => _request(r.id), onRFQ: () => _newRFQ(r.id)),
              ),
              _Tab.rfqs => _StockList(
                path: '/v1/rfqs',
                empty: EmptyState(icon: Icons.request_quote_outlined, title: l.pc_noRFQs),
                item: (c, r) => Card(
                  child: ListTile(
                    key: Key('rfq-${r.id}'),
                    leading: const Icon(Icons.request_quote_outlined),
                    title: Text('${r.json['no']}${'${r.json['title'] ?? ''}'.isEmpty ? '' : ' · ${r.json['title']}'}'),
                    subtitle: Text(
                      [
                        rfqStatusLabel(l, r.status),
                        l.pc_rfqCounts('${r.json['lines']}', '${r.json['parties']}', '${r.json['quotes']}'),
                        if (r.json['due_on'] != null) '${l.pc_dueOn}: ${r.json['due_on']}',
                      ].join(' · '),
                    ),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: () => _openRFQ(r.id),
                  ),
                ),
              ),
              _Tab.purchases => _StockList(
                path: '/v1/purchases',
                empty: EmptyState(icon: Icons.receipt_long_outlined, title: l.noPurchases),
                item: (c, r) => _PurchaseTile(row: r, onEdit: () => _editPurchase(r.id), onOpen: () => _openPurchase(r.id)),
              ),
              _Tab.prices => const PricesTab(),
              _Tab.trips => _StockList(
                path: '/v1/trips',
                empty: EmptyState(icon: Icons.local_shipping_outlined, title: l.trip_none),
                item: (c, r) => Card(
                  child: ListTile(
                    key: Key('trip-${r.id}'),
                    leading: Icon(r.json['cold_excursion'] == true ? Icons.thermostat : Icons.local_shipping_outlined),
                    title: Text(
                      [
                        '${r.json['code']}',
                        if (r.json['to_name'] != null || '${r.json['to_text'] ?? ''}'.isNotEmpty)
                          '${r.json['to_name'] ?? r.json['to_text']}',
                      ].join(' · '),
                    ),
                    subtitle: Text(
                      [
                        tripStatusText(l, r.status),
                        tripTime(r.json['planned_at']),
                        if ('${r.json['vehicle_no'] ?? ''}'.isNotEmpty) '${r.json['vehicle_no']}',
                        if (r.json['cold_excursion'] == true) l.trip_excursionFlag,
                      ].join(' · '),
                    ),
                    trailing: const Icon(Icons.chevron_right),
                    onTap: () => _openTrip(r.id),
                  ),
                ),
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
                        if (r.json['kind'] == 'supplier') scoreText(l, r.json['score']),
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

  Future<void> _openPurchase(String id) async {
    await context.push<void>('/settings/stock/po/$id');
    if (mounted) await ref.read(stockListProvider('/v1/purchases').notifier).refresh();
  }

  Future<void> _newTrip() async {
    final id = await context.push<String>('/settings/stock/trip-form');
    if (!mounted) return;
    ref.invalidate(stockListProvider('/v1/trips'));
    if (id != null) await _openTrip(id);
  }

  Future<void> _openTrip(String id) async {
    await context.push<void>('/settings/stock/trip/$id');
    if (mounted) ref.invalidate(stockListProvider('/v1/trips'));
  }

  Future<void> _request(String? id) async {
    final saved = await context.push<bool>('/settings/stock/request${id == null ? '' : '?id=$id'}');
    if (saved == true && mounted) await ref.read(stockListProvider('/v1/purchase-requests').notifier).refresh();
  }

  Future<void> _newRFQ(String? requestId) async {
    final id = await context.push<String>('/settings/stock/rfq-form${requestId == null ? '' : '?request=$requestId'}');
    if (!mounted) return;
    ref.invalidate(stockListProvider('/v1/purchase-requests'));
    ref.invalidate(stockListProvider('/v1/rfqs'));
    if (id != null) await _openRFQ(id);
  }

  Future<void> _openRFQ(String id) async {
    await context.push<void>('/settings/stock/rfq/$id');
    if (!mounted) return;
    ref.invalidate(stockListProvider('/v1/rfqs'));
    ref.invalidate(stockListProvider('/v1/purchases'));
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

class _RequestTile extends ConsumerWidget {
  const _RequestTile({required this.row, required this.onEdit, required this.onRFQ});
  final StockRow row;
  final VoidCallback onEdit, onRFQ;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final r = row;
    final lines = (r.json['lines'] as List? ?? const []).cast<Map<String, dynamic>>();
    final canRFQ = ref.watch(canProvider('purchases.edit'));
    // The action sits under the text, not as a ListTile trailing: a button there eats a small phone's row.
    return Card(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          ListTile(
            key: Key('request-${r.id}'),
            leading: const Icon(Icons.playlist_add_check),
            title: Text(
              '${r.json['no']} · ${lines.map((x) => '${x['item_name']} ${fmtQ(x['qty'])} ${x['unit'] ?? ''}').join(', ')}',
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
            ),
            subtitle: Text(
              [
                requestStatusLabel(l, r.status),
                if (r.json['need_by'] != null) '${l.pc_needBy}: ${r.json['need_by']}',
                if ('${r.json['requested_by_name'] ?? ''}'.isNotEmpty) l.pc_requestedBy('${r.json['requested_by_name']}'),
              ].join(' · '),
            ),
            onTap: r.status == 'open' ? onEdit : null,
          ),
          if ((r.status == 'open' && canRFQ) || (r.status != 'open' && r.json['rfq_id'] != null))
            Padding(
              padding: const EdgeInsetsDirectional.only(end: 8, bottom: 4),
              child: Align(
                alignment: AlignmentDirectional.centerEnd,
                child: r.status == 'open'
                    ? TextButton(key: Key('request-rfq-${r.id}'), onPressed: onRFQ, child: Text(l.pc_makeRFQ))
                    : TextButton(
                        key: Key('request-open-rfq-${r.id}'),
                        onPressed: () => context.push('/settings/stock/rfq/${r.json['rfq_id']}'),
                        child: Text(l.pc_rfqs),
                      ),
              ),
            ),
        ],
      ),
    );
  }
}

class _PurchaseTile extends ConsumerWidget {
  const _PurchaseTile({required this.row, required this.onEdit, required this.onOpen});
  final StockRow row;
  final VoidCallback onEdit, onOpen;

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
        onTap: editable ? onEdit : onOpen,
        leading: const Icon(Icons.receipt_long_outlined),
        title: Text((r.json['party_name'] as String?) ?? '—'),
        subtitle: Text(
          [
            ?r.json['po_no'],
            r.json['date'] ?? '',
            purchaseStatusLabel(l, r.status),
            '$lines ${l.items.toLowerCase()}',
            if (r.total != null) _qty(r.total),
          ].join(' · '),
        ),
        trailing: switch (r.status) {
          'approved' || 'ordered' when canReceive && (r.json['receipts'] as List? ?? const []).isEmpty => TextButton(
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
