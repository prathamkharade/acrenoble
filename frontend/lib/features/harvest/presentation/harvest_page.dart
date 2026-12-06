import 'dart:async';

import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../farm/data/farm_repository.dart';
import '../../work/presentation/record_sheet.dart' show PlaceOption, placeOptions;
import '../application/harvest_controllers.dart';
import '../data/harvest_repository.dart';

String fmtQty(num? n) => n == null ? '0' : (n == n.roundToDouble() ? n.toInt().toString() : n.toStringAsFixed(2));

String lotStatusLabel(AppLocalizations l, String s) => switch (s) {
  'in_store' => l.lotStatus_in_store,
  'part_sold' => l.lotStatus_part_sold,
  'sold' => l.lotStatus_sold,
  'processed' => l.lotStatus_processed,
  'wasted' => l.lotStatus_wasted,
  'split' => l.lotStatus_split,
  _ => s,
};

String saleStatusLabel(AppLocalizations l, String s) => switch (s) {
  'pending' => l.pendingApproval,
  'confirmed' => l.saleStatus_confirmed,
  'paid' => l.saleStatus_paid,
  'cancelled' => l.saleStatus_cancelled,
  'rejected' => l.rejected,
  _ => s,
};

void _snack(BuildContext context, Object e) =>
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));

/// More → Harvest & sales: harvest lots (record, tap → trace) and sales (new sale from lots).
class HarvestPage extends ConsumerStatefulWidget {
  const HarvestPage({super.key});

  @override
  ConsumerState<HarvestPage> createState() => _HarvestPageState();
}

class _HarvestPageState extends ConsumerState<HarvestPage> with TickerProviderStateMixin {
  TabController? _tc;
  int _len = 0;

  @override
  void dispose() {
    _tc?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final canSales = ref.watch(canProvider('sales.view'));
    final len = canSales ? 2 : 1;
    if (_tc == null || _len != len) {
      _tc?.dispose();
      _tc = TabController(length: len, vsync: this)..addListener(() => setState(() {}));
      _len = len;
    }
    final onSales = _tc!.index == 1;
    final fab = !onSales && ref.watch(canProvider('harvest.create'))
        ? AdaptiveFab(key: const Key('harvest-record'), onPressed: _recordLot, icon: Icons.add, label: l.recordHarvest)
        : onSales && ref.watch(canProvider('sales.create'))
        ? AdaptiveFab(
            key: const Key('harvest-new-sale'),
            onPressed: _newSale,
            icon: Icons.point_of_sale,
            label: l.newSale,
          )
        : null;
    return Scaffold(
      appBar: AppBar(
        title: Text(l.harvestSales),
        bottom: TabBar(
          controller: _tc,
          tabs: [
            Tab(text: l.lots),
            if (canSales) Tab(text: l.sales),
          ],
        ),
      ),
      floatingActionButton: fab,
      body: TabBarView(
        controller: _tc,
        children: [
          _List(
            path: '/v1/lots',
            empty: EmptyState(icon: Icons.agriculture_outlined, title: l.noLots),
            item: (c, r) => Card(
              child: ListTile(
                key: Key('lot-${r.code}'),
                leading: const Icon(Icons.inventory_outlined),
                title: Text('${r.code}  ${r.json['crop_name'] ?? ''}'.trim()),
                subtitle: Text(
                  [
                    r.json['date'] ?? '',
                    l.lotLeft(fmtQty(r.qtyLeft), fmtQty(r.qty), r.unit),
                    lotStatusLabel(l, r.status),
                    if (r.pending) l.savedOffline,
                  ].join(' · '),
                ),
                trailing: const Icon(Icons.chevron_right),
                onTap: r.pending
                    ? null
                    : () => context.go('/settings/harvest/lot/${r.id}?code=${Uri.encodeComponent(r.code)}'),
              ),
            ),
          ),
          if (canSales)
            _List(
              path: '/v1/sales',
              empty: EmptyState(icon: Icons.point_of_sale, title: l.noSales),
              item: (c, r) {
                final lines = (r.json['lines'] as List? ?? const []).cast<Map<String, dynamic>>();
                return Card(
                  child: ListTile(
                    leading: const Icon(Icons.point_of_sale),
                    title: Text((r.json['party_name'] as String?) ?? l.walkIn),
                    subtitle: Text(
                      [
                        r.json['date'] ?? '',
                        saleStatusLabel(l, r.status),
                        lines.map((x) => '${x['lot_code']} ${fmtQty(x['qty'] as num?)} ${x['unit'] ?? ''}').join(', '),
                        if (r.total != null) fmtQty(r.total),
                      ].join(' · '),
                    ),
                  ),
                );
              },
            ),
        ],
      ),
    );
  }

  Future<void> _recordLot() async {
    final l = AppLocalizations.of(context);
    final repo = ref.read(harvestRepositoryProvider);
    final lang = Localizations.localeOf(context).languageCode;
    var places = placeOptions();
    unawaited(ref.read(farmRepositoryProvider).sync().then((_) => places = placeOptions(), onError: (_) {}));
    List<HarvestOption> grades = const [];
    try {
      grades = await repo.grades(lang);
    } catch (_) {}
    if (!mounted) return;
    final qty = TextEditingController();
    PlaceOption? place;
    String? grade;
    var unit = 'kg';
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => StatefulBuilder(
        builder: (dc, set) => AlertDialog(
          title: Text(l.recordHarvest),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              DropdownButtonFormField<PlaceOption>(
                key: const Key('lot-place'),
                initialValue: place,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.place, helperText: places.isEmpty ? l.choosePlace : null),
                items: [
                  for (final p in places)
                    DropdownMenuItem(
                      value: p,
                      child: Text(p.label, overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => set(() => place = v),
              ),
              TextField(
                key: const Key('lot-qty'),
                controller: qty,
                keyboardType: const TextInputType.numberWithOptions(decimal: true),
                decoration: InputDecoration(labelText: l.quantity),
              ),
              DropdownButtonFormField<String>(
                initialValue: unit,
                decoration: InputDecoration(labelText: l.unit),
                items: [
                  for (final u in const ['kg', 'quintal', 't', 'pcs']) DropdownMenuItem(value: u, child: Text(u)),
                ],
                onChanged: (v) => set(() => unit = v ?? unit),
              ),
              if (grades.isNotEmpty)
                DropdownButtonFormField<String>(
                  key: const Key('lot-grade'),
                  initialValue: grade,
                  isExpanded: true,
                  decoration: InputDecoration(labelText: l.grade),
                  items: [
                    for (final g in grades)
                      DropdownMenuItem(
                        value: g.id,
                        child: Text(g.label, overflow: TextOverflow.ellipsis),
                      ),
                  ],
                  onChanged: (v) => set(() => grade = v),
                ),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(key: const Key('lot-save'), onPressed: () => Navigator.of(dc).pop(true), child: Text(l.save)),
          ],
        ),
      ),
    );
    final q = num.tryParse(qty.text.trim().replaceAll(',', '.'));
    if (ok != true || !mounted || place == null || q == null || q <= 0) return;
    try {
      final row = await repo.recordLot({
        'qty': q,
        'unit': unit,
        'grade': ?grade,
        'sources': [
          {place!.key: place!.id},
        ],
      });
      if (row == null && mounted) {
        ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.savedOffline)));
      }
    } catch (e) {
      if (mounted) _snack(context, e);
    }
    await ref.read(harvestListProvider('/v1/lots').notifier).refresh();
  }

  Future<void> _newSale() async {
    final l = AppLocalizations.of(context);
    final repo = ref.read(harvestRepositoryProvider);
    List<HarvestRow> lots;
    List<HarvestOption> buyers;
    try {
      lots = await repo.sellableLots();
      buyers = await repo.buyers();
    } catch (e) {
      if (mounted) _snack(context, e);
      return;
    }
    if (!mounted) return;
    final qty = TextEditingController();
    final price = TextEditingController();
    String? lot = lots.firstOrNull?.id;
    String? buyer;
    final ok = await showDialog<bool>(
      context: context,
      builder: (dc) => StatefulBuilder(
        builder: (dc, set) => AlertDialog(
          title: Text(l.newSale),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              DropdownButtonFormField<String?>(
                key: const Key('sale-buyer'),
                initialValue: buyer,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.buyer),
                items: [
                  DropdownMenuItem(value: null, child: Text(l.walkIn)),
                  for (final b in buyers)
                    DropdownMenuItem(
                      value: b.id,
                      child: Text(b.label, overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => set(() => buyer = v),
              ),
              DropdownButtonFormField<String>(
                key: const Key('sale-lot'),
                initialValue: lot,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.lot, helperText: lots.isEmpty ? l.noLots : null),
                items: [
                  for (final r in lots)
                    DropdownMenuItem(
                      value: r.id,
                      child: Text(
                        '${r.code} · ${l.lotLeft(fmtQty(r.qtyLeft), fmtQty(r.qty), r.unit)}',
                        overflow: TextOverflow.ellipsis,
                      ),
                    ),
                ],
                onChanged: (v) => set(() => lot = v),
              ),
              TextField(
                key: const Key('sale-qty'),
                controller: qty,
                keyboardType: const TextInputType.numberWithOptions(decimal: true),
                decoration: InputDecoration(labelText: l.quantity),
              ),
              TextField(
                key: const Key('sale-price'),
                controller: price,
                keyboardType: const TextInputType.numberWithOptions(decimal: true),
                decoration: InputDecoration(labelText: l.pricePerUnit),
              ),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(key: const Key('sale-save'), onPressed: () => Navigator.of(dc).pop(true), child: Text(l.save)),
          ],
        ),
      ),
    );
    final q = num.tryParse(qty.text.trim().replaceAll(',', '.'));
    final p = num.tryParse(price.text.trim().replaceAll(',', '.'));
    if (ok != true || !mounted || lot == null || q == null || p == null) return;
    try {
      await repo.createSale({
        'party_id': ?buyer,
        'lines': [
          {'lot_id': lot, 'qty': q, 'price': p},
        ],
      });
    } catch (e) {
      if (mounted) _snack(context, e);
    }
    await ref.read(harvestListProvider('/v1/sales').notifier).refresh();
    ref.invalidate(harvestListProvider('/v1/lots'));
  }
}

class _List extends ConsumerWidget {
  const _List({required this.path, required this.empty, required this.item});
  final String path;
  final Widget empty;
  final Widget Function(BuildContext, HarvestRow) item;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final state = ref.watch(harvestListProvider(path));
    final ctrl = ref.read(harvestListProvider(path).notifier);
    return ContentWidth(
      child: PagedListView<HarvestRow>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        header: path == '/v1/lots'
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
