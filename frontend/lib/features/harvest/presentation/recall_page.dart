import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:go_router/go_router.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth, EmptyState;
import '../../farm/data/farm_repository.dart';
import '../../work/presentation/work_fields.dart' show DateTile;
import '../data/harvest_repository.dart';
import 'harvest_page.dart' show fmtQty, lotStatusLabel;

String _ymd(DateTime d) => '${d.year}-${d.month.toString().padLeft(2, '0')}-${d.day.toString().padLeft(2, '0')}';

/// Recall (GET /v1/recall): by lot (that lot and every lot split from it) or by product (lots whose places
/// got that chemical in a date range before harvest). Shows what is still in store and the buyers who got
/// each lot, so they can be called. Online; the last answer per query is kept for offline reading.
class RecallPage extends ConsumerStatefulWidget {
  const RecallPage({super.key, this.lotId, this.code});
  final String? lotId;
  final String? code;

  @override
  ConsumerState<RecallPage> createState() => _RecallPageState();
}

class _RecallPageState extends ConsumerState<RecallPage> {
  List<Map<String, dynamic>> _products = const [];
  String? _product;
  DateTime? _from, _to;
  Future<Map<String, dynamic>>? _result;

  @override
  void initState() {
    super.initState();
    if (widget.lotId != null) {
      _result = _query('/v1/recall?lot_id=${widget.lotId}');
    } else {
      ref
          .read(farmRepositoryProvider)
          .chemProducts()
          .then((v) => mounted ? setState(() => _products = v) : null, onError: (_) {});
    }
  }

  Future<Map<String, dynamic>> _query(String path) => ref.read(harvestRepositoryProvider).getJson(path);

  void _find() {
    if (_product == null) return;
    final q = [
      'product_id=$_product',
      if (_from != null) 'from=${_ymd(_from!)}',
      if (_to != null) 'to=${_ymd(_to!)}',
    ].join('&');
    setState(() {
      _result = _query('/v1/recall?$q');
    });
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    return Scaffold(
      appBar: AppBar(title: Text(widget.code == null ? l.recall : l.recallOf(widget.code!))),
      body: ContentWidth(
        child: ListView(
          key: const Key('recall-list'),
          padding: const EdgeInsets.all(Tokens.md),
          children: [
            if (widget.lotId == null) ...[
              Text(l.recallByProductHelp, style: Theme.of(context).textTheme.bodySmall),
              DropdownButtonFormField<String>(
                key: const Key('recall-product'),
                initialValue: _product,
                isExpanded: true,
                decoration: InputDecoration(labelText: l.product),
                items: [
                  for (final p in _products)
                    DropdownMenuItem(
                      value: p['id'] as String,
                      child: Text(p['name'] as String? ?? '', overflow: TextOverflow.ellipsis),
                    ),
                ],
                onChanged: (v) => setState(() => _product = v),
              ),
              DateTile(
                label: l.fromDate,
                value: _from,
                onPick: (d) => setState(() => _from = d),
                onClear: () => setState(() => _from = null),
              ),
              DateTile(
                label: l.toDate,
                value: _to,
                onPick: (d) => setState(() => _to = d),
                onClear: () => setState(() => _to = null),
              ),
              Align(
                alignment: AlignmentDirectional.centerEnd,
                child: FilledButton.icon(
                  key: const Key('recall-find'),
                  onPressed: _product == null ? null : _find,
                  icon: const Icon(Icons.search),
                  label: Text(l.findLots),
                ),
              ),
              const Divider(),
            ],
            if (_result != null)
              FutureBuilder<Map<String, dynamic>>(
                future: _result,
                builder: (c, s) {
                  if (s.hasError) {
                    return EmptyState(icon: Icons.cloud_off_outlined, title: ApiException.from(s.error!).message);
                  }
                  if (!s.hasData) return const Center(child: CircularProgressIndicator());
                  return _Result(s.data!);
                },
              ),
          ],
        ),
      ),
    );
  }
}

class _Result extends StatelessWidget {
  const _Result(this.d);
  final Map<String, dynamic> d;

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final lots = ((d['lots'] as List?) ?? const []).cast<Map<String, dynamic>>();
    final buyers = ((d['buyers'] as List?) ?? const []).cast<Map<String, dynamic>>();
    final unit = lots.isEmpty ? '' : (lots.first['unit'] as String? ?? '');
    final head = Theme.of(context).textTheme.titleMedium;
    if (lots.isEmpty) return EmptyState(icon: Icons.inventory_2_outlined, title: l.recallNoLots);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Card(
          child: ListTile(
            key: const Key('recall-summary'),
            leading: const Icon(Icons.warehouse_outlined),
            title: Text(l.recallInStore('${fmtQty(d['in_store'] as num?)} $unit'.trim())),
            subtitle: Text(l.recallCounts(lots.length, buyers.length)),
          ),
        ),
        Padding(
          padding: const EdgeInsets.only(top: Tokens.md),
          child: Text(l.lots, style: head),
        ),
        for (final x in lots)
          ListTile(
            key: Key('recall-lot-${x['code']}'),
            contentPadding: EdgeInsets.zero,
            leading: Icon(x['cold_excursion'] == true ? Icons.thermostat : Icons.inventory_outlined),
            title: Text('${x['code'] ?? ''} · ${x['date'] ?? ''}'),
            subtitle: Text(
              [
                l.lotLeft(fmtQty(x['qty_left'] as num?), fmtQty(x['qty'] as num?), x['unit'] as String? ?? ''),
                lotStatusLabel(l, x['status'] as String? ?? ''),
                if (x['cold_excursion'] == true) l.trip_excursionFlag,
              ].join(' · '),
            ),
            onTap: () => context.push('/settings/harvest/lot/${x['id']}?code=${Uri.encodeComponent('${x['code']}')}'),
          ),
        Padding(
          padding: const EdgeInsets.only(top: Tokens.md),
          child: Text(l.recallBuyers, style: head),
        ),
        if (buyers.isEmpty) Text(l.recallNoBuyers),
        for (final b in buyers)
          Card(
            child: ExpansionTile(
              key: Key('recall-buyer-${b['party_name']}'),
              leading: const Icon(Icons.person_outline),
              title: Text((b['party_name'] as String?)?.isNotEmpty == true ? b['party_name'] as String : l.walkIn),
              subtitle: Text('${fmtQty(b['qty'] as num?)} $unit'.trim()),
              children: [
                for (final s in ((b['sales'] as List?) ?? const []).cast<Map<String, dynamic>>())
                  ListTile(
                    dense: true,
                    title: Text('${s['date'] ?? ''} · ${s['lot_code'] ?? ''}'),
                    trailing: Text(fmtQty(s['qty'] as num?)),
                  ),
              ],
            ),
          ),
      ],
    );
  }
}
