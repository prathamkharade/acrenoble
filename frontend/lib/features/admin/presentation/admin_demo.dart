import 'package:flutter_riverpod/flutter_riverpod.dart';
import 'package:material_ui/material_ui.dart';

import '../../../core/network/api_exception.dart';
import '../application/admin_controllers.dart';
import '../data/admin_repository.dart';

/// Admin → Farms: the demo farm card (store reviewers and sales demos sign in as demo.reviewer / demo.worker).
/// Shows when it was last rebuilt; super_admin can rebuild it now (everything changed on the demo is wiped).
class DemoCard extends ConsumerStatefulWidget {
  const DemoCard({super.key, required this.canReset});
  final bool canReset;

  @override
  ConsumerState<DemoCard> createState() => _DemoCardState();
}

class _DemoCardState extends ConsumerState<DemoCard> {
  Map<String, dynamic>? _status;
  bool _busy = false;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final s = await ref.read(adminRepositoryProvider).demoStatus();
      if (mounted) setState(() => _status = s);
    } catch (_) {
      // The card is a convenience: the farms list below still works without it.
    }
  }

  Future<void> _reset() async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('Reset the demo farm?'),
        content: const Text(
          'Everything anyone changed, added or deleted on the demo farm is wiped and it is built again '
          'from scratch. Anyone signed in to it is signed out. This takes a few seconds.',
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(ctx, false), child: const Text('Cancel')),
          FilledButton(
            key: const Key('demo-reset-confirm'),
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('Reset'),
          ),
        ],
      ),
    );
    if (ok != true || !mounted) return;
    final messenger = ScaffoldMessenger.of(context);
    setState(() => _busy = true);
    try {
      final s = await ref.read(adminRepositoryProvider).resetDemo();
      if (!mounted) return;
      setState(() => _status = s);
      ref.invalidate(adminOrgsProvider);
      messenger.showSnackBar(const SnackBar(content: Text('Demo farm is fresh again')));
    } catch (e) {
      messenger.showSnackBar(SnackBar(content: Text(ApiException.from(e).message)));
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final s = _status;
    if (s == null) return const SizedBox.shrink();
    final enabled = s['enabled'] == true;
    final built = DateTime.tryParse('${s['built_at']}')?.toLocal();
    final when = built == null ? 'not built yet' : 'last rebuilt ${built.toString().substring(0, 16)}';
    return Card(
      key: const Key('demo-card'),
      margin: const EdgeInsets.fromLTRB(12, 8, 12, 0),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          ListTile(
            leading: const Icon(Icons.slideshow_outlined),
            title: Text('Demo farm  ·  ${s['code']}'),
            subtitle: Text(
              enabled
                  ? 'Sign in as demo.reviewer or demo.worker · $when · rebuilt every night after 03:00 IST'
                  : 'Off on this server (set DEMO_ENABLED=true and DEMO_PASSWORD)',
              key: const Key('demo-status'),
            ),
          ),
          if (widget.canReset && enabled)
            Padding(
              padding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
              child: Align(
                alignment: AlignmentDirectional.centerEnd,
                child: _busy
                    ? const SizedBox.square(dimension: 24, child: CircularProgressIndicator(strokeWidth: 2))
                    : FilledButton.tonalIcon(
                        key: const Key('demo-reset'),
                        onPressed: _reset,
                        icon: const Icon(Icons.restart_alt),
                        label: const Text('Reset demo'),
                      ),
              ),
            ),
        ],
      ),
    );
  }
}
