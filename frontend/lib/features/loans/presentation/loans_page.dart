import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/access/org_access.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../../ledger/presentation/books_widgets.dart';
import '../data/loans_repository.dart';
import 'loan_forms.dart';

/// Money → Loans & finance (M13-B2): the farm's loans (tap → schedule, receive / repay) and finance records
/// (insurance, subsidies, schemes, tax dues). Needs see_money and loans.view or finance_records.view.
class LoansPage extends ConsumerStatefulWidget {
  const LoansPage({super.key});

  @override
  ConsumerState<LoansPage> createState() => _LoansPageState();
}

enum _Tab { loans, finance }

class _LoansPageState extends ConsumerState<LoansPage> with TickerProviderStateMixin {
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
      if (ref.watch(canProvider('loans.view'))) _Tab.loans,
      if (ref.watch(canProvider('finance_records.view'))) _Tab.finance,
    ];
    if (_tc == null || tabs.length != _tabs.length) {
      _tc?.dispose();
      _tc = TabController(length: tabs.length, vsync: this)..addListener(() => setState(() {}));
      _tabs = tabs;
    }
    final current = tabs.isEmpty ? null : tabs[_tc!.index.clamp(0, tabs.length - 1)];
    final fab = switch (current) {
      _Tab.loans when ref.watch(canProvider('loans.create')) => AdaptiveFab(
        key: const Key('loans-add'),
        onPressed: () async {
          final row = await showLoanForm(context, ref, null);
          if (row != null && context.mounted) {
            ref.invalidate(loanListProvider);
            await context.push('/money/loans/${row['id']}');
          }
        },
        icon: Icons.add,
        label: l.ln_addLoan,
      ),
      _Tab.finance when ref.watch(canProvider('finance_records.create')) => AdaptiveFab(
        key: const Key('finance-add'),
        onPressed: () async {
          if (await showFinanceForm(context, ref, null)) ref.invalidate(financeListProvider);
        },
        icon: Icons.add,
        label: l.ln_addRecord,
      ),
      _ => null,
    };
    return Scaffold(
      appBar: AppBar(
        title: Text(l.ln_title),
        bottom: tabs.length < 2
            ? null
            : TabBar(
                controller: _tc,
                tabs: [
                  for (final t in tabs)
                    Tab(
                      key: Key('loans-tab-${t.name}'),
                      text: switch (t) {
                        _Tab.loans => l.ln_loans,
                        _Tab.finance => l.ln_finance,
                      },
                    ),
                ],
              ),
      ),
      floatingActionButton: fab,
      body: tabs.isEmpty
          ? EmptyState(icon: Icons.lock_outline, title: l.ln_title)
          : TabBarView(
              controller: _tc,
              children: [
                for (final t in tabs)
                  switch (t) {
                    _Tab.loans => const _LoanList(),
                    _Tab.finance => const _FinanceList(),
                  },
              ],
            ),
    );
  }
}

class _LoanList extends ConsumerWidget {
  const _LoanList();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final state = ref.watch(loanListProvider);
    final ctrl = ref.read(loanListProvider.notifier);
    return ContentWidth(
      child: PagedListView<Json>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        empty: EmptyState(icon: Icons.account_balance_outlined, title: l.ln_noLoans),
        itemBuilder: (c, j) {
          final overdue = (j['overdue_amount'] as num? ?? 0) > 0;
          return Card(
            child: AmountRow(
              key: Key('loan-${j['id']}'),
              label: '${j['lender_name']} · ${loanKindLabel(l, '${j['kind']}')}',
              sub: [
                if (j['status'] != 'active') loanStatusLabel(l, '${j['status']}'),
                if (overdue) l.ln_overdueAmount(bookMoney(ref, c, j['overdue_amount'] as num)),
                if (!overdue && j['next_due_on'] != null)
                  l.ln_nextDue('${j['next_due_on']}', bookMoney(ref, c, j['next_due_amount'] as num? ?? 0)),
                if ('${j['purpose'] ?? ''}'.isNotEmpty) j['purpose'],
              ].join(' · '),
              amount: j['outstanding'] as num? ?? 0,
              onTap: () => context.push('/money/loans/${j['id']}'),
            ),
          );
        },
      ),
    );
  }
}

class _FinanceList extends ConsumerWidget {
  const _FinanceList();

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final state = ref.watch(financeListProvider);
    final ctrl = ref.read(financeListProvider.notifier);
    final canEdit = ref.watch(canProvider('finance_records.edit'));
    return ContentWidth(
      child: PagedListView<Json>(
        state: state,
        onRefresh: ctrl.refresh,
        onLoadMore: ctrl.loadMore,
        empty: EmptyState(icon: Icons.policy_outlined, title: l.ln_noRecords),
        itemBuilder: (c, j) => Card(
          child: AmountRow(
            key: Key('finance-${j['id']}'),
            label: '${j['title']}',
            sub: [
              financeKindLabel(l, '${j['kind']}'),
              financeStatusLabel(l, '${j['status']}'),
              if (j['provider_name'] != null) j['provider_name'],
              if (j['due_on'] != null) l.ln_dueOn('${j['due_on']}'),
              if (j['end_on'] != null) l.ln_endsOn('${j['end_on']}'),
            ].join(' · '),
            amount: j['amount'] as num? ?? 0,
            onTap: canEdit
                ? () async {
                    if (await showFinanceForm(c, ref, j)) ref.invalidate(financeListProvider);
                  }
                : null,
          ),
        ),
      ),
    );
  }
}
