// M10c-B9: bugs found by the battle test, each pinned by a test.
import 'package:app/features/money/application/money_controllers.dart';
import 'package:flutter_test/flutter_test.dart';

void main() {
  test('money lists ask only for sorts the API allows (budgets: no "date" column)', () {
    // API sort whitelists (backend/internal/money/*.go): budgets period_from/updated_at; others date.
    const allowed = {
      '/v1/budgets': {'period_from', 'updated_at'},
      '/v1/expenses': {'date', 'updated_at'},
      '/v1/payments': {'date', 'updated_at'},
      '/v1/worker-ledger': {'date', 'created_at'},
      '/v1/people': {'name', 'updated_at'},
    };
    for (final e in allowed.entries) {
      final sort = MoneyListController((path: e.key, person: null)).initialQuery.sort;
      expect(e.value, contains(sort!.replaceFirst('-', '')), reason: '${e.key} sorts by $sort');
    }
  });
}
