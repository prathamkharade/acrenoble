import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../data/ledger_repository.dart';
import 'books_widgets.dart';
import 'journal.dart';

/// Books → an account's entries between two dates: opening balance, each line with the running balance,
/// closing balance. Tap a line → the whole entry.
class AccountLedgerPage extends ConsumerStatefulWidget {
  const AccountLedgerPage({super.key, required this.accountId, this.name, this.from, this.to});
  final String accountId;
  final String? name, from, to;

  @override
  ConsumerState<AccountLedgerPage> createState() => _AccountLedgerPageState();
}

class _AccountLedgerPageState extends ConsumerState<AccountLedgerPage> {
  late String _from = widget.from ?? ymd(fyStart(DateTime.now()));
  late String _to = widget.to ?? ymd(DateTime.now());

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final key = (name: 'account/${widget.accountId}', from: _from, to: _to);
    final data = ref.watch(ledgerReportProvider(key));
    return Scaffold(
      appBar: AppBar(title: Text(widget.name ?? l.bk_account, overflow: TextOverflow.ellipsis)),
      body: ContentWidth(
        child: RefreshIndicator(
          onRefresh: () => ref.refresh(ledgerReportProvider(key).future),
          child: ListView(
            padding: const EdgeInsets.only(bottom: Tokens.xl),
            children: [
              Padding(
                padding: const EdgeInsets.all(Tokens.md),
                child: Wrap(
                  spacing: Tokens.sm,
                  runSpacing: Tokens.sm,
                  children: [
                    DateButton(label: l.bk_from, value: _from, onPicked: (v) => setState(() => _from = v)),
                    DateButton(label: l.bk_to, value: _to, onPicked: (v) => setState(() => _to = v)),
                  ],
                ),
              ),
              data.when(
                loading: () => const Padding(
                  padding: EdgeInsets.all(Tokens.xl),
                  child: Center(child: CircularProgressIndicator()),
                ),
                error: (e, _) => EmptyState(icon: Icons.cloud_off, title: bookError(l, e)),
                data: (j) {
                  final lines = rowsOf(j['lines']);
                  return Column(
                    children: [
                      AmountRow(
                        key: const Key('ledger-opening'),
                        label: l.bk_opening,
                        amount: j['opening'] as num,
                        strong: true,
                      ),
                      if (lines.isEmpty) ListTile(title: Text(l.bk_noEntries)),
                      for (final x in lines)
                        AmountRow(
                          label: '${x['date']} · ${x['narration']}',
                          sub: [
                            x['no'],
                            if (x['party_name'] != null) x['party_name'],
                            if (x['person_name'] != null) x['person_name'],
                            if ((x['debit'] as num) > 0)
                              '${l.bk_debit} ${bookMoney(ref, context, x['debit'] as num)}'
                            else
                              '${l.bk_credit} ${bookMoney(ref, context, x['credit'] as num)}',
                          ].join(' · '),
                          amount: x['balance'] as num,
                          onTap: () => showEntrySheet(context, ref, x['entry_id'] as String),
                        ),
                      const Divider(),
                      AmountRow(
                        key: const Key('ledger-closing'),
                        label: l.bk_closing,
                        amount: j['closing'] as num,
                        strong: true,
                      ),
                    ],
                  );
                },
              ),
            ],
          ),
        ),
      ),
    );
  }
}
