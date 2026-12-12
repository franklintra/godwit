package app

import (
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/internal/kit"
)

// kitPage is the dev-only gallery of internal/kit.
type kitPage struct{ g *kit.GalleryState }

var _ pageView = (*kitPage)(nil)

func (p *kitPage) Title() (string, string) { return "Kit", "" }
func (p *kitPage) refresh([]events.Event)  {}
func (p *kitPage) Sidebar()                {}
func (p *kitPage) Content() {
	if p.g == nil {
		p.g = kit.NewGalleryState()
	}
	kit.Gallery(p.g)
}
