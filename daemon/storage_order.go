package main

// Hour files sort before their shards. After a clock rewind a shard can
// fill gaps anywhere in the hour file. Merge in timestamp order without
// buffering all shards for the hour or changing the durable hour file.
type archiveOrder struct {
	prefix storedArchive
	emit   func(storedArchive, Frame) error
}

func (o *archiveOrder) take() error {
	f := o.prefix.Frames[0]
	if err := o.emit(o.prefix, f); err != nil {
		return err
	}
	o.prefix.Frames = o.prefix.Frames[1:]
	if len(o.prefix.Frames) == 0 {
		o.prefix = storedArchive{}
	}
	return nil
}
func (o *archiveOrder) flush() error {
	for len(o.prefix.Frames) > 0 {
		if err := o.take(); err != nil {
			return err
		}
	}
	return nil
}

// Release a disjoint prefix before allocating the next archive.
func (o *archiveOrder) before(f segment) error {
	if rows := o.prefix.Frames; len(rows) > 0 && rows[len(rows)-1].End <= f.start {
		return o.flush()
	}
	return nil
}

func (o *archiveOrder) add(f segment, a storedArchive) error {
	if f.width == hour {
		if err := o.flush(); err != nil {
			return err
		}
		o.prefix = a
		return nil
	}
	for _, r := range a.Frames {
		for len(o.prefix.Frames) > 0 && o.prefix.Frames[0].Start <= r.Start {
			if err := o.take(); err != nil {
				return err
			}
		}
		if err := o.emit(a, r); err != nil {
			return err
		}
	}
	return nil
}
