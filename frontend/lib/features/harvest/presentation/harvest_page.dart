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
import '../../work/data/work_repository.dart';
import '../../work/presentation/record_sheet.dart' show PlaceOption, placeOptions;
import '../application/harvest_controllers.dart';
import '../data/harvest_repository.dart';
import 'sale_form_page.dart';
import 'sale_page.dart';

String fmtQty(num? n) => n == null ? '0' : (n == n.roundToDouble() ? n.toInt().toString() : n.toStringAsFixed(2));

String lotStatusLabel(AppLocalizations l, String s) => switch (s) {
  'in_store' => l.lotStatus_in_store,
  'part_sold' => l.lotStatus_part_sold,
  'sold' => l.lotStatus_sold,
  'processed' => l.lotStatus_processed,
  'wasted' => l.lotStatus_wasted,
  'split' => l.lotStatus_split,
  'merged' => l.lotStatus_merged,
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
        actions: [
          IconButton(
            key: const Key('harvest-scan'),
            tooltip: l.scanLabel,
            icon: const Icon(Icons.qr_code_scanner),
            onPressed: () => context.push('/settings/harvest/scan'),
          ),
          if (canSales)
            IconButton(
              key: const Key('harvest-recall'),
              tooltip: l.recall,
              icon: const Icon(Icons.campaign_outlined),
              onPressed: () => context.push('/settings/harvest/recall'),
            ),
        ],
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
                    key: Key('sale-${r.id}'),
                    onTap: r.pending
                        ? null
                        : () async {
                            await Navigator.of(c).push(MaterialPageRoute<void>(builder: (_) => SalePage(saleId: r.id)));
                            ref.invalidate(harvestListProvider('/v1/sales'));
                          },
                    leading: const Icon(Icons.point_of_sale),
                    title: Text((r.json['party_name'] as String?) ?? l.walkIn),
                    subtitle: Text(
                      [
                        r.json['date'] ?? '',
                        saleStatusLabel(l, r.status),
                        if (r.pending) l.savedOffline,
                        if ((r.json['open_complaints'] as num? ?? 0) > 0) l.openComplaints((r.json['open_complaints'] as num).toInt()),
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
    var items = const <Map<String, dynamic>>[];
    if (ref.read(canProvider('stock.view'))) {
      try {
        items = await ref.read(workRepositoryProvider).pickOptions('/v1/items');
      } catch (_) {}
    }
    if (!mounted) return;
    String? item;
    final qty = TextEditingController();
    PlaceOption? place;
    String? grade;
    var unit = 'kg';
    var plants = <HarvestOption>[];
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
                onChanged: (v) => set(() {
                  place = v;
                  plants = [];
                }),
              ),
              if (place?.key == 'plot_id')
                Align(
                  alignment: AlignmentDirectional.centerStart,
                  child: TextButton.icon(
                    key: const Key('lot-plants'),
                    icon: const Icon(Icons.park_outlined),
                    label: Text(plants.isEmpty ? l.pickPlants : l.plantsPicked(plants.length)),
                    onPressed: () async {
                      final picked = await _pickPlants(place!.id);
                      if (picked != null) set(() => plants = picked);
                    },
                  ),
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
              if (items.isNotEmpty)
                DropdownButtonFormField<String?>(
                  key: const Key('lot-item'),
                  initialValue: item,
                  isExpanded: true,
                  decoration: InputDecoration(labelText: l.lotStockItem, helperText: l.lotStockItemHelp, helperMaxLines: 2),
                  items: [
                    DropdownMenuItem<String?>(child: Text(l.noneLabel)),
                    for (final i in items)
                      DropdownMenuItem<String?>(
                        value: i['id'] as String,
                        child: Text('${i['name'] ?? ''} (${i['unit'] ?? ''})', overflow: TextOverflow.ellipsis),
                      ),
                  ],
                  onChanged: (v) => set(() => item = v),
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
        'item_id': ?item,
        'sources': plants.isEmpty
            ? [
                {place!.key: place!.id},
              ]
            : [
                for (final p in plants) {'plant_id': p.id},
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
    final saved = await Navigator.of(context).push<bool>(MaterialPageRoute(builder: (_) => const SaleFormPage()));
    if (saved != true || !mounted) return;
    await ref.read(harvestListProvider('/v1/sales').notifier).refresh();
    ref.invalidate(harvestListProvider('/v1/lots'));
  }

  /// Plants of one row of the plot, ticked to record per-plant yield (lot sources).
  Future<List<HarvestOption>?> _pickPlants(String plotId) async {
    final l = AppLocalizations.of(context);
    final repo = ref.read(harvestRepositoryProvider);
    final row = TextEditingController();
    var plants = <HarvestOption>[];
    final picked = <String>{};
    String? err;
    return showDialog<List<HarvestOption>>(
      context: context,
      builder: (dc) => StatefulBuilder(
        builder: (dc, set) => AlertDialog(
          title: Text(l.pickPlants),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              Row(
                children: [
                  Expanded(
                    child: TextField(
                      key: const Key('plants-row'),
                      controller: row,
                      keyboardType: TextInputType.number,
                      decoration: InputDecoration(labelText: l.rowNo, errorText: err),
                    ),
                  ),
                  TextButton(
                    key: const Key('plants-load'),
                    onPressed: () async {
                      final n = int.tryParse(row.text.trim());
                      if (n == null || n <= 0) return set(() => err = l.enterQuantity);
                      try {
                        final list = await repo.plantsInRow(plotId, n);
                        set(() {
                          plants = list;
                          err = list.isEmpty ? l.noPlantsInRow : null;
                        });
                      } catch (e) {
                        set(() => err = ApiException.from(e).message);
                      }
                    },
                    child: Text(l.show),
                  ),
                ],
              ),
              for (final p in plants)
                CheckboxListTile(
                  contentPadding: EdgeInsets.zero,
                  value: picked.contains(p.id),
                  title: Text(p.label),
                  onChanged: (v) => set(() => v == true ? picked.add(p.id) : picked.remove(p.id)),
                ),
            ],
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(), child: Text(l.cancel)),
            FilledButton(
              key: const Key('plants-done'),
              onPressed: () => Navigator.of(dc).pop([for (final p in plants) if (picked.contains(p.id)) p]),
              child: Text(l.done),
            ),
          ],
        ),
      ),
    );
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
