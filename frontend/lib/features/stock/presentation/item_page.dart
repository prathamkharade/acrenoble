import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../core/pagination/paged.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../../shared/widgets/record_form.dart';
import '../data/stock_repository.dart';
import 'stock_forms.dart';

final itemProvider = FutureProvider.autoDispose.family<StockRow, String>(
  (ref, id) => ref.read(stockRepositoryProvider).get('/v1/items/$id'),
);

/// The stock ledger of one item, newest first.
class ItemMovesController extends PagedNotifier<StockRow> {
  ItemMovesController(this.itemId);
  final String itemId;

  @override
  ListQuery get initialQuery => ListQuery(sort: '-date', filters: {'item_id': itemId});

  @override
  Future<PageData<StockRow>> fetch(ListQuery query, String? cursor) =>
      ref.read(stockRepositoryProvider).list('/v1/stock-moves', query, cursor);
}

final itemMovesProvider = NotifierProvider.autoDispose.family<ItemMovesController, PagedState<StockRow>, String>(
  ItemMovesController.new,
);

String _qty(num? n) => n == null ? '0' : (n == n.roundToDouble() ? n.toInt().toString() : n.toStringAsFixed(2));

/// Stock → item: balance in each store, the ledger, and "Move stock" (issue, return, transfer…).
class ItemPage extends ConsumerWidget {
  const ItemPage({super.key, required this.itemId, this.name});
  final String itemId;
  final String? name;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final item = ref.watch(itemProvider(itemId));
    final moves = ref.watch(itemMovesProvider(itemId));
    final ctrl = ref.read(itemMovesProvider(itemId).notifier);
    final canMove = ref.watch(canProvider('stock.create'));
    final row = item.value;
    return Scaffold(
      appBar: AppBar(
        title: Text(row?.name ?? name ?? l.stock, overflow: TextOverflow.ellipsis),
        actions: [
          if (row != null && ref.watch(canProvider('stock.edit')))
            IconButton(
              key: const Key('item-label'),
              tooltip: l.medicineLabel,
              icon: const Icon(Icons.vaccines_outlined),
              onPressed: () async {
                final ok = await editEntity(
                  context,
                  ref,
                  base: '/v1/items',
                  title: l.medicineLabel,
                  row: ApiRow(row.json),
                  fields: [
                    FieldSpec('milk_withdrawal_days', l.milkWithdrawalDays, FieldKind.integer, min: 0, max: 365),
                    FieldSpec('meat_withdrawal_days', l.meatWithdrawalDays, FieldKind.integer, min: 0, max: 365),
                    FieldSpec('repeat_days', l.repeatDays, FieldKind.integer, min: 1, max: 3650),
                  ],
                  keyPrefix: 'item-label',
                );
                if (ok) ref.invalidate(itemProvider(itemId));
              },
            ),
          if (row != null && ref.watch(canProvider('stock.edit')))
            IconButton(
              key: const Key('item-pack'),
              tooltip: l.packAndDensity,
              icon: const Icon(Icons.inventory_2_outlined),
              onPressed: () async {
                final ok = await editEntity(
                  context,
                  ref,
                  base: '/v1/items',
                  title: l.packAndDensity,
                  row: ApiRow(row.json),
                  fields: [
                    FieldSpec('pack_name', l.packName, FieldKind.text),
                    FieldSpec('pack_qty', l.packQty, FieldKind.number, helper: row.unit),
                    FieldSpec('density', l.densityLabel, FieldKind.number, helper: l.densityHelp),
                  ],
                  keyPrefix: 'item',
                );
                if (ok) ref.invalidate(itemProvider(itemId));
              },
            ),
        ],
      ),
      floatingActionButton: !canMove || row == null
          ? null
          : AdaptiveFab(
              key: const Key('item-move'),
              icon: Icons.swap_horiz,
              label: l.moveStock,
              onPressed: () async {
                if (await showStockMoveDialog(context, ref, row)) {
                  ref.invalidate(itemProvider(itemId));
                  await ctrl.refresh();
                }
              },
            ),
      body: ContentWidth(
        child: PagedListView<StockRow>(
          state: moves,
          onRefresh: () async {
            ref.invalidate(itemProvider(itemId));
            await ctrl.refresh();
          },
          onLoadMore: ctrl.loadMore,
          header: item.when(
            loading: () => const LinearProgressIndicator(),
            error: (e, _) => ListTile(title: Text(ApiException.from(e).message)),
            data: (r) {
              final stores = ((r.json['stores'] as List?) ?? const []).cast<Map<String, dynamic>>();
              return Column(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  ListTile(
                    leading: const Icon(Icons.inventory_2_outlined),
                    title: Text(l.inStock(_qty(r.balance), r.unit)),
                    subtitle: r.low ? Text(l.lowStock) : null,
                    trailing: r.low ? const Icon(Icons.warning_amber_rounded) : null,
                  ),
                  if (stores.isNotEmpty)
                    Padding(
                      padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
                      child: Text(l.stockByStore, style: Theme.of(context).textTheme.titleSmall),
                    ),
                  for (final s in stores)
                    ListTile(
                      dense: true,
                      leading: const Icon(Icons.warehouse_outlined),
                      title: Text((s['store_name'] as String?) ?? l.noStore, overflow: TextOverflow.ellipsis),
                      trailing: Text('${_qty(s['balance'] as num?)} ${r.unit}'),
                    ),
                  Padding(
                    padding: const EdgeInsets.fromLTRB(16, 12, 16, 4),
                    child: Text(l.stockMoves, style: Theme.of(context).textTheme.titleSmall),
                  ),
                ],
              );
            },
          ),
          empty: EmptyState(icon: Icons.swap_horiz, title: l.noMoves),
          itemBuilder: (c, m) {
            final q = m.json['qty'] as num? ?? 0;
            final entered = m.json['entered_unit'] == null
                ? ''
                : ' (${_qty(m.json['entered_qty'] as num?)} ${m.json['entered_unit']})';
            return ListTile(
              leading: Icon(q >= 0 ? Icons.call_received : Icons.call_made),
              title: Text('${moveKindLabel(l, m.kind)} · ${q >= 0 ? '+' : ''}${_qty(q)} ${row?.unit ?? ''}$entered'),
              subtitle: Text(
                [
                  m.json['date'] ?? '',
                  if (m.json['store_name'] != null) m.json['store_name'],
                  if ((m.json['notes'] as String? ?? '').isNotEmpty) m.json['notes'],
                ].join(' · '),
                maxLines: 2,
                overflow: TextOverflow.ellipsis,
              ),
            );
          },
        ),
      ),
    );
  }
}

extension on StockRow {
  String get kind => json['kind'] as String? ?? '';
}
