import 'package:material_ui/material_ui.dart';

/// Space a list leaves under its last row so the floating button never hides a row's actions.
const fabClearance = 96.0;

/// Floating action with a text label where it fits; on narrow phones or with large text
/// it shrinks to the round icon button (label kept as tooltip + screen-reader name) so it
/// covers less of the list.
class AdaptiveFab extends StatelessWidget {
  const AdaptiveFab({super.key, required this.onPressed, required this.icon, required this.label});
  final VoidCallback onPressed;
  final IconData icon;
  final String label;

  @override
  Widget build(BuildContext context) {
    final mq = MediaQuery.of(context);
    final roomy = mq.size.width / mq.textScaler.scale(1) >= 360;
    return FloatingActionButton.extended(heroTag: null, 
      onPressed: onPressed,
      tooltip: label,
      isExtended: roomy,
      icon: Icon(icon),
      label: Text(label),
    );
  }
}
