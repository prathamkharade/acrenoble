import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/format/org_format.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/paged_list_view.dart' show EmptyState;
import '../../../shared/widgets/record_form.dart' show FieldOptions, ymd;
import '../../ledger/presentation/books_widgets.dart' show DateButton;
import '../../loans/presentation/loan_forms.dart' show PartyField;

/// M13-B6: electricity bills (Assets → Bills) and the solar savings card (machine page).
/// A bill is for an electricity meter and a period; the server compares it with the meter's readings
/// (mismatch over 5 %), posts it to the ledger and takes payments to the power company.

const billsPath = '/v1/utility-bills';
final _numFmt = FilteringTextInputFormatter.allow(RegExp(r'[0-9.]'));

num? _parse(TextEditingController c) => num.tryParse(c.text.trim());
String _txt(Object? v) => v == null ? '' : '$v';

String _money(WidgetRef ref, num? x) {
  if (x == null) return '—';
  return ref.watch(orgFormatProvider).value?.money(x, decimals: 0) ?? x.toStringAsFixed(0);
}

String billError(AppLocalizations l, Object e) {
  final x = ApiException.from(e);
  return switch (x.code) {
    'has_payments' => l.eb_hasPayments,
    'already_exists' => l.eb_duplicate,
    _ => x.message,
  };
}

/// The Bills tab: newest period first, mismatch and unpaid flags.
class BillsTab extends ConsumerWidget {
  const BillsTab({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    return EntityList(
      path: billsPath,
      empty: EmptyState(icon: Icons.receipt_long_outlined, title: l.eb_none),
      item: (c, r) => BillTile(r.json),
    );
  }
}

class BillTile extends ConsumerWidget {
  const BillTile(this.b, {super.key});
  final Map<String, dynamic> b;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    final mismatch = b['mismatch'] == true;
    final metered = b['units_metered'] as num?;
    final paid = b['status'] == 'paid';
    return Card(
      child: ListTile(
        key: Key('bill-${b['period_from']}'),
        leading: Icon(
          mismatch ? Icons.report_problem_outlined : Icons.receipt_long_outlined,
          color: mismatch ? Theme.of(context).colorScheme.error : null,
        ),
        title: Text(
          '${b['meter_name'] ?? ''} · ${b['period_from']} – ${b['period_to']}',
          overflow: TextOverflow.ellipsis,
        ),
        subtitle: Text(
          [
            if (b['total'] != null) _money(ref, b['total'] as num),
            paid ? l.eb_paid : l.eb_unpaid,
            if (mismatch)
              l.eb_mismatch(_txt(b['units_billed']), _txt(metered), _txt(b['mismatch_pct']))
            else if (metered != null)
              l.eb_metered(_txt(metered))
            else
              l.eb_noReadings,
          ].join(' · '),
          maxLines: 2,
          overflow: TextOverflow.ellipsis,
        ),
        onTap: ref.watch(canProvider('energy.edit')) && ref.watch(seeMoneyProvider)
            ? () async {
                if (await showBillForm(context, ref, b)) {
                  await ref.read(entityListProvider(billsPath).notifier).refresh();
                }
              }
            : null,
      ),
    );
  }
}

/// Add or edit a bill; edit also offers "mark paid" (a payment to the power company) and delete.
Future<bool> showBillForm(BuildContext context, WidgetRef ref, Map<String, dynamic>? r) async {
  final l = AppLocalizations.of(context);
  final api = ref.read(entityApiProvider);
  FieldOptions meters;
  try {
    final page = await api.get('/v1/meters', {'kind': 'electricity', 'limit': '100'});
    meters = [
      for (final m in (page['items'] as List? ?? const []).cast<Map<String, dynamic>>())
        if (m['kind'] == 'electricity') ('${m['id']}', m['name'] as String? ?? ''),
    ];
  } catch (e) {
    if (context.mounted) {
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(billError(l, e))));
    }
    return false;
  }
  if (!context.mounted) return false;
  if (meters.isEmpty && r == null) {
    ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(l.eb_noMeter)));
    return false;
  }
  final now = DateTime.now();
  String? meter = r?['meter_id'] as String? ?? (meters.isEmpty ? null : meters.first.$1);
  String? provider = r?['provider_id'] as String?;
  String? from = r?['period_from'] as String? ?? ymd(DateTime(now.year, now.month - 1, 1));
  String? to = r?['period_to'] as String? ?? ymd(DateTime(now.year, now.month, 0));
  String? due = r?['due_on'] as String?;
  TextEditingController ctl(String k) => TextEditingController(text: _txt(r?[k]));
  final consumer = TextEditingController(text: r?['consumer_no'] as String? ?? '');
  final units = ctl('units_billed'), fixed = ctl('fixed'), energy = ctl('energy'), tax = ctl('tax');
  final expKwh = ctl('export_kwh'), expCredit = ctl('export_credit'), total = ctl('total');
  String? err;
  Widget numField(String key, String label, TextEditingController c) => TextField(
    key: Key('bill-$key'),
    controller: c,
    keyboardType: const TextInputType.numberWithOptions(decimal: true),
    inputFormatters: [_numFmt],
    decoration: InputDecoration(labelText: label),
  );
  final ok = await showDialog<bool>(
    context: context,
    builder: (c) => StatefulBuilder(
      builder: (c, set) => AlertDialog(
        title: Text(r == null ? l.eb_add : l.eb_edit),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            DropdownButtonFormField<String>(
              key: const Key('bill-meter'),
              isExpanded: true,
              initialValue: meter,
              decoration: InputDecoration(labelText: l.eb_meter),
              items: [
                for (final m in meters)
                  DropdownMenuItem(
                    value: m.$1,
                    child: Text(m.$2, overflow: TextOverflow.ellipsis),
                  ),
              ],
              onChanged: r == null ? (v) => set(() => meter = v) : null,
            ),
            PartyField(
              key: const ValueKey('bill-provider'),
              kinds: const ['supplier', 'service', 'government'],
              label: l.eb_provider,
              value: provider,
              onChanged: (v) => set(() => provider = v),
            ),
            TextField(
              key: const Key('bill-consumer'),
              controller: consumer,
              decoration: InputDecoration(labelText: l.eb_consumerNo),
            ),
            const SizedBox(height: Tokens.sm),
            Wrap(
              spacing: Tokens.sm,
              runSpacing: Tokens.sm,
              children: [
                DateButton(
                  key: const Key('bill-from'),
                  label: l.eb_from,
                  value: from ?? '—',
                  onPicked: (x) => set(() => from = x),
                ),
                DateButton(
                  key: const Key('bill-to'),
                  label: l.eb_to,
                  value: to ?? '—',
                  onPicked: (x) => set(() => to = x),
                ),
                DateButton(
                  key: const Key('bill-due'),
                  label: l.eb_due,
                  value: due ?? '—',
                  onPicked: (x) => set(() => due = x),
                ),
              ],
            ),
            numField('units', l.eb_unitsBilled, units),
            numField('fixed', l.eb_fixed, fixed),
            numField('energy', l.eb_energy, energy),
            numField('tax', l.eb_tax, tax),
            numField('export-kwh', l.eb_exportKwh, expKwh),
            numField('export-credit', l.eb_exportCredit, expCredit),
            numField('total', l.eb_total, total),
            if (err != null)
              Padding(
                padding: const EdgeInsets.only(top: Tokens.sm),
                child: Text(
                  err!,
                  key: const Key('bill-error'),
                  style: TextStyle(color: Theme.of(c).colorScheme.error),
                ),
              ),
          ],
        ),
        actions: [
          if (r != null &&
              r['status'] != 'paid' &&
              r['provider_id'] != null &&
              ref.read(canProvider('payments.create')))
            TextButton(
              key: const Key('bill-pay'),
              onPressed: () async {
                final open = ((r['total'] as num? ?? 0) - (r['paid'] as num? ?? 0));
                try {
                  await api.create('/v1/payments', {
                    'party_id': r['provider_id'],
                    'direction': 'out',
                    'amount': open,
                    'method': 'bank',
                    'allocations': [
                      {'bill_id': r['id'], 'amount': open},
                    ],
                  });
                  if (c.mounted) Navigator.pop(c, true);
                } catch (e) {
                  set(() => err = billError(l, e));
                }
              },
              child: Text(l.eb_pay),
            ),
          if (r != null && ref.read(canProvider('energy.delete')))
            TextButton(
              key: const Key('bill-delete'),
              onPressed: () async {
                try {
                  await api.delete('$billsPath/${r['id']}');
                  if (c.mounted) Navigator.pop(c, true);
                } catch (e) {
                  set(() => err = billError(l, e));
                }
              },
              child: Text(l.delete),
            ),
          TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('bill-save'),
            onPressed: () async {
              if (meter == null || from == null || to == null || _parse(total) == null) {
                set(() => err = l.eb_errRequired);
                return;
              }
              final body = <String, dynamic>{
                'provider_id': provider,
                'consumer_no': consumer.text.trim(),
                'period_from': from,
                'period_to': to,
                'due_on': due,
                'units_billed': _parse(units),
                'fixed': _parse(fixed) ?? 0,
                'energy': _parse(energy) ?? 0,
                'tax': _parse(tax) ?? 0,
                'export_kwh': _parse(expKwh),
                'export_credit': _parse(expCredit) ?? 0,
                'total': _parse(total),
              };
              try {
                if (r == null) {
                  await api.create(billsPath, {...body, 'meter_id': meter});
                } else {
                  await api.patch('$billsPath/${r['id']}', r['version'] as int, body);
                }
                if (c.mounted) Navigator.pop(c, true);
              } catch (e) {
                set(() => err = billError(l, e));
              }
            },
            child: Text(l.save),
          ),
        ],
      ),
    ),
  );
  return ok == true;
}

String solarMissingLabel(AppLocalizations l, String k) => switch (k) {
  'solar_readings' => l.solar_m_solar_readings,
  'tariff' => l.solar_m_tariff,
  'export_meter' => l.solar_m_export_meter,
  'export_rate' => l.solar_m_export_rate,
  'asset_cost' => l.solar_m_asset_cost,
  'useful_life' => l.solar_m_useful_life,
  _ => k,
};

final solarProvider = FutureProvider.autoDispose.family<Map<String, dynamic>, String>(
  (ref, id) => ref.read(entityApiProvider).get('/v1/insights/solar/$id'),
);

/// Solar savings of a plant: shown on the machine page when the machine has a solar meter.
class SolarCard extends ConsumerWidget {
  const SolarCard(this.assetId, {super.key});
  final String assetId;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    if (!ref.watch(canProvider('energy.view'))) return const SizedBox.shrink();
    final l = AppLocalizations.of(context);
    final s = ref.watch(solarProvider(assetId)).value;
    if (s == null || s['applicable'] != true) return const SizedBox.shrink();
    String n(Object? x) => x is num ? (x == x.roundToDouble() ? x.toStringAsFixed(0) : x.toStringAsFixed(1)) : '—';
    final missing = (s['missing'] as List? ?? const []).cast<String>();
    final payback = s['payback_months'] as num?;
    final lines = <String>[
      l.solar_generated(n(s['lifetime_kwh'])),
      if (s['projected_lifetime_kwh'] != null) l.solar_projected(n(s['projected_lifetime_kwh'])),
      if (s['monthly_savings'] != null) l.solar_monthly(_money(ref, s['monthly_savings'] as num)),
      if (s['net_cost'] != null)
        l.solar_netCost(_money(ref, s['net_cost'] as num), _money(ref, s['subsidy'] as num? ?? 0)),
      if (payback != null) l.solar_payback(n(payback / 12), n(payback)),
      if (s['roi_pct'] != null) l.solar_roi(n(s['roi_pct'])),
      if (missing.isNotEmpty) l.solar_missing(missing.map((k) => solarMissingLabel(l, k)).join(', ')),
    ];
    return Card(
      key: const Key('solar-card'),
      child: Padding(
        padding: const EdgeInsets.all(Tokens.md),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Row(
              children: [
                const Icon(Icons.solar_power_outlined),
                const SizedBox(width: Tokens.sm),
                Expanded(child: Text(l.solar_title, key: const Key('solar-title'), style: Theme.of(context).textTheme.titleMedium)),
              ],
            ),
            const SizedBox(height: Tokens.sm),
            for (final x in lines)
              Padding(
                padding: const EdgeInsets.only(bottom: Tokens.xs),
                child: Text(x),
              ),
          ],
        ),
      ),
    );
  }
}
