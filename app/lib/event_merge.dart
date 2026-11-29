import 'models.dart';

/// Puts [incoming] into [events], a transcript held in seq order with each
/// seq once, and returns the events that were not there before, in seq
/// order.
///
/// The daemon may deliver the same event more than once (in a page and as a
/// live push, or again after a reconnect) and in either order, so every way
/// into a chat's list goes through here. An event already held keeps its
/// object, and with it the state of its tile.
List<Event> mergeEvents(List<Event> events, Iterable<Event> incoming) {
  final added = <Event>[];
  for (final e in incoming) {
    if (events.isEmpty || e.seq > events.last.seq) {
      events.add(e);
      added.add(e);
      continue;
    }
    final i = _lowerBound(events, e.seq);
    if (i < events.length && events[i].seq == e.seq) continue;
    events.insert(i, e);
    added.add(e);
  }
  for (var i = 1; i < added.length; i++) {
    if (added[i].seq < added[i - 1].seq) {
      added.sort((a, b) => a.seq.compareTo(b.seq));
      break;
    }
  }
  return added;
}

/// The index of the first event with a seq of at least [seq].
int _lowerBound(List<Event> events, int seq) {
  var lo = 0, hi = events.length;
  while (lo < hi) {
    final mid = (lo + hi) >> 1;
    if (events[mid].seq < seq) {
      lo = mid + 1;
    } else {
      hi = mid;
    }
  }
  return lo;
}
