import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';
import 'package:uuid/uuid.dart';

import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../../../shared/widgets/paged_list_view.dart' show ContentWidth, showSavedOffline;
import '../data/money_repository.dart';
import 'money_widgets.dart';

const payMethods = ['cash', 'upi', 'bank', 'cheque'];

String payMethodLabel(AppLocalizations l, String m) => switch (m) {
  'cash' => l.method_cash,
  'upi' => l.method_upi,
  'bank' => l.method_bank,
  'cheque' => l.method_cheque,
  _ => m,
};

/// One open purchase (we owe) or confirmed sale (they owe) a payment can settle.
class OpenBill {
  OpenBill({required this.id, required this.isSale, required this.label, required this.open});
  final String id;
  final bool isSale;
  final String label;
  final num open;
  bool on = false;
  final amount = TextEditingController();
}

num? _num(String s) => num.tryParse(s.trim().replaceAll(',', '.'));

/// Money → Payments → new / edit: party, paid out or received, amount, method, and which of that
/// party's open purchases and sales it settles. Purchases and sales can be mixed to net off a
/// party that both sells to and buys from the farm: for a payment out, sales count against it.
/// Online only (allocations need the current open amounts).
class PaymentFormPage extends ConsumerStatefulWidget {
  const PaymentFormPage({super.key, this.paymentId});
  final String? paymentId;

  @override
  ConsumerState<PaymentFormPage> createState() => _PaymentFormPageState();
}

class _PaymentFormPageState extends ConsumerState<PaymentFormPage> {
  MoneyRepository get _repo => ref.read(moneyRepositoryProvider);
  final _amount = TextEditingController();
  final _ref = TextEditingController();
  final _notes = TextEditingController();
  List<(String, String)> _parties = const [];
  String? _party;
  String _direction = 'out', _method = 'cash';
  int _version = 0;
  bool _busy = true, _saving = false;
  List<OpenBill> _bills = const [];
  Map<String, num> _was = const {}; // allocations of the payment being edited
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  @override
  void dispose() {
    _amount.dispose();
    _ref.dispose();
    _notes.dispose();
    super.dispose();
  }

  Future<void> _load() async {
    try {
      final r = await _repo.getJson('/v1/parties', {'sort': 'name', 'limit': 100});
      _parties = [
        for (final p in (r['items'] as List).cast<Map<String, dynamic>>())
          (p['id'] as String, p['name'] as String? ?? ''),
      ];
      if (widget.paymentId != null) {
        final p = await _repo.getJson('/v1/payments/${widget.paymentId}');
        _party = p['party_id'] as String?;
        _direction = p['direction'] as String? ?? 'out';
        _method = p['method'] as String? ?? 'cash';
        _amount.text = '${p['amount'] ?? ''}';
        _ref.text = p['ref'] as String? ?? '';
        _notes.text = p['notes'] as String? ?? '';
        _version = (p['version'] as num?)?.toInt() ?? 1;
        _was = {
          for (final a in ((p['allocations'] as List?) ?? const []).cast<Map<String, dynamic>>())
            if ((a['purchase_id'] ?? a['sale_id']) case final String id) id: (a['amount'] as num?) ?? 0,
        };
      }
      if (_party != null) await _loadBills();
    } catch (e) {
      if (mounted) showMoneyError(context, e);
    }
    if (mounted) setState(() => _busy = false);
  }

  /// The party's purchases with something unpaid and its confirmed sales. For an edit, what this
  /// payment had allocated counts as open again (the server takes it back first).
  Future<void> _loadBills() async {
    final party = _party!;
    final res = await Future.wait([
      _repo.getJson('/v1/purchases', {'filter[party_id]': party, 'limit': 100}),
      _repo.getJson('/v1/sales', {'filter[party_id]': party, 'limit': 100}),
    ]);
    final bills = <OpenBill>[];
    for (final (i, r) in res.indexed) {
      for (final x in (r['items'] as List).cast<Map<String, dynamic>>()) {
        final id = x['id'] as String;
        final status = x['status'] as String? ?? '';
        final ok = i == 0
            ? const ['approved', 'ordered', 'received', 'paid'].contains(status)
            : const ['confirmed', 'paid'].contains(status);
        final open = ((x['total'] as num?) ?? 0) - ((x['paid'] as num?) ?? 0) + (_was[id] ?? 0);
        if (!ok || open <= 0.005) continue;
        final b = OpenBill(
          id: id,
          isSale: i == 1,
          label: '${x['date'] ?? ''}${(x['invoice_no'] as String? ?? '').isEmpty ? '' : ' · ${x['invoice_no']}'}',
          open: open,
        );
        if (_was.containsKey(id)) {
          b.on = true;
          b.amount.text = '${_was[id]}';
        }
        bills.add(b);
      }
    }
    if (mounted) setState(() => _bills = bills);
  }

  num get _net {
    num n = 0;
    for (final b in _bills.where((b) => b.on)) {
      final a = _num(b.amount.text) ?? 0;
      final forward = (_direction == 'out') != b.isSale;
      n += forward ? a : -a;
    }
    return n;
  }

  Future<void> _save() async {
    final l = AppLocalizations.of(context);
    final amount = _num(_amount.text);
    if (_party == null || amount == null || amount <= 0) {
      setState(() => _error = l.paymentNeedsPartyAmount);
      return;
    }
    if (_net > amount + 0.005 || _net < -0.005) {
      setState(() => _error = l.allocationsOverAmount);
      return;
    }
    final allocs = [
      for (final b in _bills.where((b) => b.on && (_num(b.amount.text) ?? 0) > 0))
        {b.isSale ? 'sale_id' : 'purchase_id': b.id, 'amount': _num(b.amount.text)},
    ];
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      final body = {
        'amount': amount,
        'method': _method,
        'ref': _ref.text.trim(),
        'notes': _notes.text.trim(),
        'allocations': allocs,
      };
      final res = widget.paymentId == null
          ? await _repo.sendOffline('POST', '/v1/payments', {
              'id': const Uuid().v7(),
              'party_id': _party,
              'direction': _direction,
              ...body,
            })
          : await _repo.sendOffline('PATCH', '/v1/payments/${widget.paymentId}', {...body, 'version': _version});
      if (!mounted) return;
      if (res == null) showSavedOffline(context);
      Navigator.of(context).pop(true);
    } catch (e) {
      if (mounted) setState(() => _error = ApiException.from(e).message);
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final editing = widget.paymentId != null;
    return Scaffold(
      appBar: AppBar(title: Text(editing ? l.editPayment : l.addPayment)),
      body: _busy
          ? const Center(child: CircularProgressIndicator())
          : ContentWidth(
              child: ListView(
                key: const Key('payment-form'),
                padding: const EdgeInsets.fromLTRB(16, 8, 16, 96),
                children: [
                  DropdownButtonFormField<String>(
                    key: const Key('payment-party'),
                    initialValue: _party,
                    isExpanded: true,
                    decoration: InputDecoration(labelText: l.party),
                    items: [
                      for (final (id, name) in _parties)
                        DropdownMenuItem(
                          value: id,
                          child: Text(name, overflow: TextOverflow.ellipsis),
                        ),
                    ],
                    onChanged: editing
                        ? null
                        : (v) {
                            setState(() {
                              _party = v;
                              _bills = const [];
                            });
                            if (v != null) {
                              _loadBills().catchError((Object e) {
                                if (mounted) showMoneyError(this.context, e);
                              });
                            }
                          },
                  ),
                  const SizedBox(height: 8),
                  SegmentedButton<String>(
                    key: const Key('payment-direction'),
                    segments: [
                      ButtonSegment(value: 'out', label: Text(l.direction_out), icon: const Icon(Icons.call_made)),
                      ButtonSegment(value: 'in', label: Text(l.direction_in), icon: const Icon(Icons.call_received)),
                    ],
                    selected: {_direction},
                    onSelectionChanged: editing ? null : (s) => setState(() => _direction = s.first),
                  ),
                  TextField(
                    key: const Key('payment-amount'),
                    controller: _amount,
                    onChanged: (_) => setState(() {}),
                    keyboardType: const TextInputType.numberWithOptions(decimal: true),
                    decoration: InputDecoration(labelText: l.amount),
                  ),
                  DropdownButtonFormField<String>(
                    initialValue: _method,
                    isExpanded: true,
                    decoration: InputDecoration(labelText: l.method),
                    items: [for (final m in payMethods) DropdownMenuItem(value: m, child: Text(payMethodLabel(l, m)))],
                    onChanged: (v) => setState(() => _method = v ?? _method),
                  ),
                  TextField(
                    controller: _ref,
                    maxLength: 120,
                    decoration: InputDecoration(labelText: l.reference),
                  ),
                  TextField(
                    controller: _notes,
                    decoration: InputDecoration(labelText: l.notesNoNames),
                  ),
                  if (_bills.isNotEmpty) ...[
                    Padding(
                      padding: const EdgeInsets.only(top: 12),
                      child: Text(l.settleAgainst, style: Theme.of(context).textTheme.titleSmall),
                    ),
                    Text(l.settleAgainstHint, style: Theme.of(context).textTheme.bodySmall),
                    for (final b in _bills)
                      CheckboxListTile(
                        key: Key('alloc-${b.id}'),
                        contentPadding: EdgeInsets.zero,
                        value: b.on,
                        onChanged: (v) => setState(() {
                          b.on = v ?? false;
                          if (b.on && b.amount.text.isEmpty) b.amount.text = b.open.toStringAsFixed(2);
                        }),
                        title: Text(
                          '${b.isSale ? l.sale : l.purchase} · ${b.label}',
                          overflow: TextOverflow.ellipsis,
                          maxLines: 2,
                        ),
                        subtitle: b.on
                            ? TextField(
                                controller: b.amount,
                                onChanged: (_) => setState(() {}),
                                keyboardType: const TextInputType.numberWithOptions(decimal: true),
                                decoration: InputDecoration(labelText: l.openAmount(b.open.toStringAsFixed(2))),
                              )
                            : Text(l.openAmount(b.open.toStringAsFixed(2))),
                      ),
                    ListTile(
                      contentPadding: EdgeInsets.zero,
                      title: Text(l.netSettled),
                      trailing: Text(_net.toStringAsFixed(2)),
                    ),
                  ],
                  if (_error != null)
                    Padding(
                      padding: const EdgeInsets.only(top: 8),
                      child: Text(_error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
                    ),
                  const SizedBox(height: 16),
                  Align(
                    alignment: AlignmentDirectional.centerEnd,
                    child: FilledButton(
                      key: const Key('payment-save'),
                      onPressed: _saving ? null : _save,
                      child: Text(l.save),
                    ),
                  ),
                ],
              ),
            ),
    );
  }
}
