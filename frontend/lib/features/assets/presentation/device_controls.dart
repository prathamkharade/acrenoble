import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../app/theme/app_theme.dart';
import '../../../core/access/org_access.dart';
import '../../../core/network/api_exception.dart';
import '../../../l10n/gen/app_localizations.dart';
import '../data/assets_repository.dart';

/// Valve/pump controls on a sensor sheet (M10b): interlock checks, one button per command (on-commands ask for
/// minutes), a second confirm step, and the device's last commands (the audit trail). Online only.
class DeviceControls extends ConsumerStatefulWidget {
  const DeviceControls(this.deviceId, {super.key});
  final String deviceId;

  @override
  ConsumerState<DeviceControls> createState() => _DeviceControlsState();
}

class _DeviceControlsState extends ConsumerState<DeviceControls> {
  Map<String, dynamic>? _data;
  Object? _error;
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    if (ref.read(canProvider('automation.view'))) _load();
  }

  Future<void> _load() async {
    try {
      final d = await ref.read(assetsRepositoryProvider).deviceCommands(widget.deviceId);
      if (!mounted) return;
      setState(() {
        _data = d;
        _error = null;
      });
    } catch (e) {
      if (mounted) setState(() => _error = e);
    }
  }

  void _snack(Object e) {
    if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
  }

  Future<void> _run(Map<String, dynamic> cmd) async {
    final l = AppLocalizations.of(context);
    final repo = ref.read(assetsRepositoryProvider);
    final label = cmd['label'] as String? ?? cmd['key'] as String;
    int? minutes;
    if (cmd['duration'] == true) {
      final ctl = TextEditingController(text: '30');
      final ok = await showDialog<bool>(
        context: context,
        builder: (dc) => AlertDialog(
          title: Text(label),
          scrollable: true,
          content: TextField(
            key: const Key('command-minutes'),
            controller: ctl,
            keyboardType: TextInputType.number,
            decoration: InputDecoration(labelText: l.runForMinutes, helperText: l.runForMinutesHelp),
          ),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(
              key: const Key('command-next'),
              onPressed: () => Navigator.of(dc).pop(true),
              child: Text(l.next),
            ),
          ],
        ),
      );
      minutes = int.tryParse(ctl.text.trim());
      if (ok != true || minutes == null || minutes < 1 || minutes > 720) return;
    }
    setState(() => _busy = true);
    try {
      final c = await repo.requestCommand(widget.deviceId, cmd['key'] as String, minutes);
      if (!mounted) return;
      final sure = await showDialog<bool>(
        context: context,
        builder: (dc) => AlertDialog(
          title: Text(l.confirmCommand),
          content: Text(minutes == null ? label : l.commandForMinutes(label, minutes)),
          actions: [
            TextButton(onPressed: () => Navigator.of(dc).pop(false), child: Text(l.cancel)),
            FilledButton(
              key: const Key('command-confirm'),
              onPressed: () => Navigator.of(dc).pop(true),
              child: Text(l.send),
            ),
          ],
        ),
      );
      if (sure == true) {
        await repo.confirmCommand(c['id'] as String);
      } else {
        await repo.cancelCommand(c['id'] as String);
      }
    } catch (e) {
      _snack(e);
    } finally {
      if (mounted) setState(() => _busy = false);
      await _load();
    }
  }

  @override
  Widget build(BuildContext context) {
    final l = AppLocalizations.of(context);
    final scheme = Theme.of(context).colorScheme;
    if (!ref.watch(canProvider('automation.view'))) return const SizedBox.shrink();
    final d = _data;
    if (d == null) {
      return ListTile(
        dense: true,
        title: Text(l.controls),
        subtitle: _error == null ? const LinearProgressIndicator() : Text(ApiException.from(_error!).message),
      );
    }
    final can = ref.watch(canProvider('automation.create'));
    final cmds = (d['commands'] as List).cast<Map<String, dynamic>>();
    final checks = ((d['checks'] as List?) ?? const []).cast<Map<String, dynamic>>();
    final items = ((d['items'] as List?) ?? const []).cast<Map<String, dynamic>>();
    return Column(
      key: const Key('device-controls'),
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        ListTile(dense: true, title: Text(l.controls, style: Theme.of(context).textTheme.titleSmall)),
        for (final x in checks)
          ListTile(
            dense: true,
            leading: Icon(
              x['ok'] == true ? Icons.check_circle_outline : Icons.block,
              color: x['ok'] == true ? null : scheme.error,
            ),
            title: Text(x['name'] as String? ?? '', overflow: TextOverflow.ellipsis),
            subtitle: x['ok'] == true ? null : Text(_reason(l, x['reason'] as String?)),
          ),
        if (can)
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: Tokens.md, vertical: Tokens.sm),
            child: Wrap(
              spacing: Tokens.sm,
              runSpacing: Tokens.sm,
              children: [
                for (final c in cmds)
                  (c['safe'] == true ? OutlinedButton.new : FilledButton.new)(
                    key: Key('command-${c['key']}'),
                    onPressed: _busy ? null : () => _run(c),
                    child: Text(c['label'] as String? ?? c['key'] as String),
                  ),
              ],
            ),
          ),
        for (final x in items.take(5))
          ListTile(
            dense: true,
            key: Key('command-row-${x['id']}'),
            title: Text('${x['command']} · ${_status(l, x['status'] as String)}', overflow: TextOverflow.ellipsis),
            subtitle: (x['reason'] as String? ?? '').isEmpty ? null : Text(x['reason'] as String, maxLines: 2),
            trailing: x['source'] == 'interlock' ? const Icon(Icons.shield_outlined) : null,
          ),
      ],
    );
  }
}

String _reason(AppLocalizations l, String? r) => switch (r) {
  'no_recent_reading' => l.interlockNoReading,
  'below' => l.interlockBelow,
  'above' => l.interlockAbove,
  _ => '',
};

String _status(AppLocalizations l, String s) => switch (s) {
  'pending' => l.cmdPending,
  'queued' || 'sent' => l.cmdSent,
  'acked' => l.cmdDone,
  'blocked' => l.cmdBlocked,
  'failed' => l.cmdFailed,
  _ => l.cmdCancelled,
};
