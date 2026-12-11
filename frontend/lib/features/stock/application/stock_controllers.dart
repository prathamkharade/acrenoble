import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/pagination/paged.dart';
import '../data/stock_repository.dart';

/// A list of items, purchases or the approvals inbox, keyed by API path.
class StockListController extends PagedNotifier<StockRow> {
  StockListController(this.path);
  final String path;

  @override
  ListQuery get initialQuery => switch (path) {
    '/v1/items' => const ListQuery(sort: 'name'),
    '/v1/approvals' => const ListQuery(sort: '-created_at', filters: {'status': 'pending'}),
    '/v1/purchase-requests' || '/v1/rfqs' => const ListQuery(sort: '-created_at'),
    '/v1/trips' => const ListQuery(sort: '-planned_at'),
    _ => const ListQuery(sort: '-date'),
  };

  @override
  Future<PageData<StockRow>> fetch(ListQuery query, String? cursor) => ref
      .read(stockRepositoryProvider)
      .list(path, query, cursor, extra: path == '/v1/approvals' ? const {'mine': 'true'} : const {});
}

final stockListProvider = NotifierProvider.autoDispose.family<StockListController, PagedState<StockRow>, String>(
  StockListController.new,
);
