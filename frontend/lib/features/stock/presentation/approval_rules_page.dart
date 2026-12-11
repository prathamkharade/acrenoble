import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/network/api_exception.dart';
import '../../../core/pagination/paged.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/adaptive_fab.dart';
import '../../../shared/widgets/paged_list_view.dart';
import '../data/stock_repository.dart';
import 'stock_forms.dart';

const ruleKinds = [
  'purchase',
  'asset_purchase',
  'payment',
  'expense',
  'worker_advance',
  'chemical_application',
  'sale_discount',
  'journal',
];

String ruleKindLabel(AppLocalizations l, String k) => switch (k) {
  'purchase' => l.ruleKind_purchase,
  'asset_purchase' => l.ruleKind_asset_purchase,
  'payment' => l.ruleKind_payment,
  'expense' => l.ruleKind_expense,
  'worker_advance' => l.ruleKind_worker_advance,
  'chemical_application' => l.ruleKind_chemical_application,
  'sale_discount' => l.ruleKind_sale_discount,
  'journal' => l.ruleKind_journal,
  _ => k,
};

final approvalRulesProvider = FutureProvider.autoDispose<List<StockRow>>(
  (ref) async =>
      (await ref.read(stockRepositoryProvider).list('/v1/approval-rules', const ListQuery(limit: 100), null)).items,
);

final _rolesProvider = FutureProvider.autoDispose<List<LookupOption>>(
  (ref) => ref.read(stockRepositoryProvider).roles(),
);

/// More → Approval rules (settings.edit): which purchases, payments, expenses, advances,
/// sprays and sale discounts need approval, from what amount, and by whom.
class ApprovalRulesPage extends ConsumerWidget {
  const ApprovalRulesPage({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final rules = ref.watch(approvalRulesProvider);
    final roles = ref.watch(_rolesProvider).value ?? const <LookupOption>[];
    String roleName(String? id) =>
        id == null ? l.approverDefault : (roles.where((r) => r.id == id).firstOrNull?.label ?? l.approverRole);
    return Scaffold(
      appBar: AppBar(title: Text(l.approvalRules)),
      floatingActionButton: AdaptiveFab(
        key: const Key('rule-add'),
        icon: Icons.add,
        label: l.addRule,
        onPressed: () => _edit(context, ref, null),
      ),
      body: ContentWidth(
        child: rules.when(
          loading: () => const Center(child: CircularProgressIndicator()),
          error: (e, _) => Center(child: Text(ApiException.from(e).message)),
          data: (list) => list.isEmpty
              ? EmptyState(icon: Icons.rule, title: l.noRules)
              : RefreshIndicator(
                  onRefresh: () async => ref.invalidate(approvalRulesProvider),
                  child: ListView(
                    padding: const EdgeInsets.only(bottom: 96),
                    children: [
                      for (final r in list)
                        Card(
                          child: ListTile(
                            key: Key('rule-${r.id}'),
                            leading: Icon(r.json['enabled'] == true ? Icons.rule : Icons.do_not_disturb_on_outlined),
                            title: Text(ruleKindLabel(l, r.json['kind'] as String? ?? '')),
                            subtitle: Text(
                              [
                                l.fromAmount('${r.json['min_amount'] ?? 0}'),
                                roleName(r.json['approver_role_id'] as String?),
                                if (r.json['enabled'] != true) l.off,
                              ].join(' · '),
                            ),
                            trailing: const Icon(Icons.edit_outlined),
                            onTap: () => _edit(context, ref, r),
                          ),
                        ),
                    ],
                  ),
                ),
        ),
      ),
    );
  }

  Future<void> _edit(BuildContext context, WidgetRef ref, StockRow? rule) async {
    final l = AppLocalizations.of(context);
    final roles = await ref.read(_rolesProvider.future).catchError((_) => const <LookupOption>[]);
    if (!context.mounted) return;
    final j = rule?.json ?? const <String, dynamic>{};
    var kind = j['kind'] as String? ?? 'purchase';
    var role = j['approver_role_id'] as String?;
    if (!roles.any((r) => r.id == role)) role = null;
    var enabled = j['enabled'] as bool? ?? true;
    final min = TextEditingController(text: '${j['min_amount'] ?? 0}');
    final res = await showDialog<String>(
      context: context,
      builder: (dc) => StatefulBuilder(
        builder: (dc, set) => AlertDialog(
          title: Text(rule == null ? l.addRule : l.editRule),
          scrollable: true,
          content: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              DropdownButtonFormField<String>(
                key: const Key('rule-kind'),
                initialValue: kind,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.kind),
                items: [
                  for (final k in ruleKinds)
                    DropdownMenuItem(
                      value: k,
                      child: Text(ruleKindLabel(l, k), overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: rule != null ? null : (v) => set(() => kind = v ?? kind),
              ),
              TextField(
                key: const Key('rule-min'),
                controller: min,
                keyboardType: const TextInputType.numberWithOptions(decimal: true),
                decoration: InputDecoration(labelText: l.minAmount),
              ),
              DropdownButtonFormField<String?>(
                key: const Key('rule-role'),
                initialValue: role,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.approverRole),
                items: [
                  DropdownMenuItem(value: null, child: Text(l.approverDefault, overflow: TextOverflow.ellipsis)),
                  for (final r in roles)
                    DropdownMenuItem(
                      value: r.id,
                      child: Text(r.label, overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => set(() => role = v),
              ),
              SwitchListTile(
                contentPadding: EdgeInsets.zero,
                value: enabled,
                title: Text(l.enabled),
                onChanged: (v) => set(() => enabled = v),
              ),
            ],
          ),
          actions: [
            if (rule != null) TextButton(onPressed: () => Navigator.of(dc).pop('delete'), child: Text(l.delete)),
            TextButton(onPressed: () => Navigator.of(dc).pop(), child: Text(l.cancel)),
            FilledButton(
              key: const Key('rule-save'),
              onPressed: () => Navigator.of(dc).pop('save'),
              child: Text(l.save),
            ),
          ],
        ),
      ),
    );
    if (res == null || !context.mounted) return;
    final repo = ref.read(stockRepositoryProvider);
    try {
      if (res == 'delete') {
        await repo.deleteRule(rule!.id);
      } else {
        await repo.saveRule(rule?.id, {
          if (rule == null) 'kind': kind,
          'min_amount': parseNum(min.text) ?? 0,
          'approver_role_id': role,
          'enabled': enabled,
          if (rule != null) 'version': rule.version,
        });
      }
    } catch (e) {
      if (context.mounted) showStockError(context, e);
    }
    ref.invalidate(approvalRulesProvider);
  }
}
