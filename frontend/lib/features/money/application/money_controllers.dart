import 'package:flutter_riverpod/flutter_riverpod.dart';

import '../../../core/pagination/paged.dart';
import '../data/money_repository.dart';

/// Which list: an API path plus an optional person filter (a worker's ledger).
typedef MoneyListKey = ({String path, String? person});

/// People, a worker's ledger or expenses, keyed by [MoneyListKey].
class MoneyListController extends PagedNotifier<MoneyRow> {
  MoneyListController(this.key);
  final MoneyListKey key;

  @override
  ListQuery get initialQuery => switch (key.path) {
    '/v1/people' => const ListQuery(sort: 'name', filters: {'active': 'true'}),
    '/v1/worker-ledger' => ListQuery(sort: '-date', filters: {'person_id': ?key.person}),
    '/v1/budgets' => const ListQuery(sort: '-period_from'), // budgets have no date (API sorts: period_from, updated_at)
    _ => const ListQuery(sort: '-date'),
  };

  @override
  Future<PageData<MoneyRow>> fetch(ListQuery query, String? cursor) =>
      ref.read(moneyRepositoryProvider).list(key.path, query, cursor);
}

final moneyListProvider = NotifierProvider.autoDispose.family<MoneyListController, PagedState<MoneyRow>, MoneyListKey>(
  MoneyListController.new,
);

/// One worker (balance shown on the ledger page).
final personProvider = FutureProvider.autoDispose.family<MoneyRow, String>(
  (ref, id) => ref.read(moneyRepositoryProvider).get('/v1/people/$id'),
);
