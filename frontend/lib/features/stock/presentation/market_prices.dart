import 'package:flutter/services.dart';
import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/data/entity_api.dart';
import '../../../shared/widgets/paged_list_view.dart' show EmptyState;
import '../../../shared/widgets/record_form.dart' show FieldOptions, ymd;
import '../../ledger/presentation/books_widgets.dart' show DateButton;

/// M13-B6: mandi prices (Stock → Market prices). The farm's own rows (typed or pasted as CSV) and the shared
/// Agmarknet rows; the sale form shows the latest modal price of a lot's crop.

const pricesPath = '/v1/market-prices';
final _numFmt = FilteringTextInputFormatter.allow(RegExp(r'[0-9.]'));
const priceUnits = ['quintal', 'kg', 'tonne'];

void refreshPrices(WidgetRef ref) => ref.read(entityListProvider(pricesPath).notifier).refresh();

String _n(Object? x) => x is num ? (x == x.roundToDouble() ? x.toStringAsFixed(0) : x.toStringAsFixed(2)) : '';

String priceError(AppLocalizations l, Object e) {
  final x = ApiException.from(e);
  if (x.code == 'already_exists') return l.mp_duplicate;
  if (x.fields.containsKey('min') || x.fields.containsKey('max')) return l.mp_errRange;
  return x.message;
}

class PricesTab extends ConsumerWidget {
  const PricesTab({super.key});

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final l = AppLocalizations.of(context);
    return EntityList(
      path: pricesPath,
      empty: EmptyState(icon: Icons.show_chart, title: l.mp_none),
      item: (c, r) {
        final p = r.json;
        final shared = p['shared'] == true;
        return Card(
          child: ListTile(
            key: Key('price-${p['crop_name']}-${p['market']}'),
            leading: Icon(shared ? Icons.public : Icons.show_chart),
            title: Text('${p['crop_name'] ?? ''} · ${p['market'] ?? ''}', overflow: TextOverflow.ellipsis),
            subtitle: Text(
              [
                '${_n(p['modal'])} / ${p['unit']}',
                if (p['min'] != null || p['max'] != null) '${_n(p['min'])}–${_n(p['max'])}',
                '${p['date']}',
                if ((p['variety'] as String? ?? '').isNotEmpty) p['variety'],
                if (shared) l.mp_shared,
              ].join(' · '),
              maxLines: 2,
              overflow: TextOverflow.ellipsis,
            ),
            onTap: !shared && ref.watch(canProvider('market.edit'))
                ? () async {
                    if (await showPriceForm(context, ref, p)) refreshPrices(ref);
                  }
                : null,
          ),
        );
      },
    );
  }
}

/// Add or edit one of the farm's own prices; edit also offers delete.
Future<bool> showPriceForm(BuildContext context, WidgetRef ref, Map<String, dynamic>? r) async {
  final l = AppLocalizations.of(context);
  final api = ref.read(entityApiProvider);
  FieldOptions crops;
  try {
    crops = await api.options('/v1/catalog?filter[kind]=crop&sort=name&limit=200', (x) => x['name'] as String? ?? '');
  } catch (e) {
    if (context.mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(priceError(l, e))));
    return false;
  }
  if (!context.mounted) return false;
  String? crop = r?['crop_id'] as String?;
  String date = r?['date'] as String? ?? ymd(DateTime.now());
  String unit = r?['unit'] as String? ?? 'quintal';
  final market = TextEditingController(text: r?['market'] as String? ?? '');
  final variety = TextEditingController(text: r?['variety'] as String? ?? '');
  final modal = TextEditingController(text: _n(r?['modal']));
  final min = TextEditingController(text: _n(r?['min']));
  final max = TextEditingController(text: _n(r?['max']));
  String? err;
  num? parse(TextEditingController c) => num.tryParse(c.text.trim());
  Widget num_(String key, String label, TextEditingController c) => TextField(
    key: Key('price-$key'),
    controller: c,
    keyboardType: const TextInputType.numberWithOptions(decimal: true),
    inputFormatters: [_numFmt],
    decoration: InputDecoration(labelText: label),
  );
  final ok = await showDialog<bool>(
    context: context,
    builder: (c) => StatefulBuilder(
      builder: (c, set) => AlertDialog(
        title: Text(r == null ? l.mp_add : l.mp_edit),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            DropdownButtonFormField<String>(
              key: const Key('price-crop'),
              isExpanded: true,
              initialValue: crop,
              decoration: InputDecoration(labelText: l.mp_crop),
              items: [
                for (final x in crops)
                  DropdownMenuItem(
                    value: x.$1,
                    child: Text(x.$2, overflow: TextOverflow.ellipsis),
                  ),
              ],
              onChanged: (v) => set(() => crop = v),
            ),
            TextField(
              key: const Key('price-market'),
              controller: market,
              decoration: InputDecoration(labelText: l.mp_market),
            ),
            TextField(
              key: const Key('price-variety'),
              controller: variety,
              decoration: InputDecoration(labelText: l.mp_variety),
            ),
            const SizedBox(height: Tokens.sm),
            DateButton(
              key: const Key('price-date'),
              label: l.mp_date,
              value: date,
              onPicked: (x) => set(() => date = x),
            ),
            num_('modal', l.mp_modal, modal),
            num_('min', l.mp_min, min),
            num_('max', l.mp_max, max),
            DropdownButtonFormField<String>(
              key: const Key('price-unit'),
              initialValue: unit,
              decoration: InputDecoration(labelText: l.mp_unit),
              items: [for (final u in priceUnits) DropdownMenuItem(value: u, child: Text(u))],
              onChanged: (v) => set(() => unit = v ?? unit),
            ),
            if (err != null)
              Padding(
                padding: const EdgeInsets.only(top: Tokens.sm),
                child: Text(
                  err!,
                  key: const Key('price-error'),
                  style: TextStyle(color: Theme.of(c).colorScheme.error),
                ),
              ),
          ],
        ),
        actions: [
          if (r != null && ref.read(canProvider('market.delete')))
            TextButton(
              key: const Key('price-delete'),
              onPressed: () async {
                try {
                  await api.delete('$pricesPath/${r['id']}');
                  if (c.mounted) Navigator.pop(c, true);
                } catch (e) {
                  set(() => err = priceError(l, e));
                }
              },
              child: Text(l.delete),
            ),
          TextButton(onPressed: () => Navigator.pop(c, false), child: Text(l.cancel)),
          FilledButton(
            key: const Key('price-save'),
            onPressed: () async {
              if (crop == null || market.text.trim().isEmpty || parse(modal) == null) {
                set(() => err = l.mp_errRequired);
                return;
              }
              final body = <String, dynamic>{
                'crop_id': crop,
                'market': market.text.trim(),
                'variety': variety.text.trim(),
                'date': date,
                'modal': parse(modal),
                'min': parse(min),
                'max': parse(max),
                'unit': unit,
              };
              try {
                if (r == null) {
                  await api.create(pricesPath, body);
                } else {
                  await api.patch('$pricesPath/${r['id']}', r['version'] as int, body);
                }
                if (c.mounted) Navigator.pop(c, true);
              } catch (e) {
                set(() => err = priceError(l, e));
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

/// Paste CSV rows (with a header) and import them as the farm's own prices.
Future<bool> showPriceImport(BuildContext context, WidgetRef ref) async {
  final l = AppLocalizations.of(context);
  final text = TextEditingController(text: 'crop,market,date,modal,min,max,unit\n');
  String? result;
  var changed = false;
  await showDialog<void>(
    context: context,
    builder: (c) => StatefulBuilder(
      builder: (c, set) => AlertDialog(
        title: Text(l.mp_import),
        scrollable: true,
        content: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(l.mp_importHelp),
            const SizedBox(height: Tokens.sm),
            TextField(
              key: const Key('price-csv'),
              controller: text,
              minLines: 4,
              maxLines: 10,
              style: const TextStyle(fontFamily: 'monospace'),
            ),
            if (result != null)
              Padding(
                padding: const EdgeInsets.only(top: Tokens.sm),
                child: Text(result!, key: const Key('price-import-result')),
              ),
          ],
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(c), child: Text(l.close)),
          FilledButton(
            key: const Key('price-import-go'),
            onPressed: () async {
              try {
                final out = await ref.read(entityApiProvider).post('$pricesPath/import', {'csv': text.text});
                final errs = (out['errors'] as List? ?? const []).cast<Map<String, dynamic>>();
                changed = changed || ((out['created'] as num? ?? 0) + (out['updated'] as num? ?? 0)) > 0;
                set(
                  () => result = [
                    l.mp_importDone('${out['created'] ?? 0}', '${out['updated'] ?? 0}', '${errs.length}'),
                    for (final e in errs.take(10)) l.mp_importErrors('${e['line']}', '${e['field']}'),
                  ].join('\n'),
                );
              } catch (e) {
                set(() => result = priceError(l, e));
              }
            },
            child: Text(l.mp_import),
          ),
        ],
      ),
    ),
  );
  return changed;
}

/// The latest market price of a crop for the sale form, per the lot's unit (or null).
final marketHintProvider = FutureProvider.autoDispose.family<Map<String, dynamic>?, (String, String)>((ref, k) async {
  if (!ref.watch(canProvider('market.view'))) return null;
  try {
    final out = await ref.read(entityApiProvider).get('$pricesPath/hint', {'crop_id': k.$1, 'unit': k.$2});
    return out['hint'] as Map<String, dynamic>?;
  } catch (_) {
    return null; // offline or no access: no hint
  }
});

/// "Market: 25 per kg at Pune (date) · 8% below market" under a sale line's price.
class MarketHint extends ConsumerWidget {
  const MarketHint({super.key, required this.cropId, required this.unit, required this.price});
  final String cropId, unit;
  final num? price;

  @override
  Widget build(BuildContext context, WidgetRef ref) {
    final h = ref.watch(marketHintProvider((cropId, unit))).value;
    final per = h?['per_unit'] as num?;
    if (h == null || per == null || per <= 0) return const SizedBox.shrink();
    final l = AppLocalizations.of(context);
    final gap = price == null || price == 0 ? null : ((price! - per) / per * 100).round();
    return Padding(
      padding: const EdgeInsets.only(top: Tokens.xs),
      child: Text(
        [
          l.mp_hint(_n(per), unit, '${h['market']}', '${h['date']}'),
          if (gap != null && gap > 0) l.mp_gapAbove('$gap'),
          if (gap != null && gap < 0) l.mp_gapBelow('${-gap}'),
        ].join(' · '),
        key: const Key('sale-market-hint'),
        style: Theme.of(context).textTheme.bodySmall,
      ),
    );
  }
}
