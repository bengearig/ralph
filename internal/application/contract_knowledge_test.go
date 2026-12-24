package application_test

import (
	"errors"

	"github.com/bengearig/ralph/internal/domain"
	"github.com/bengearig/ralph/internal/embed"
	embedfake "github.com/bengearig/ralph/internal/embed/fake"
	"github.com/bengearig/ralph/internal/search"
	"github.com/bengearig/ralph/internal/service"
	"github.com/bengearig/ralph/internal/store"
)

func testDocuments(s scenario) {
	app, ctx := s.a.app, s.ctx()
	s.plan()

	_, err := app.ListDocuments(ctx, service.DocumentFilter{})
	s.ok(err)
	_, err = app.CreateDocument(ctx, service.DocumentInput{
		InitiativeID: 1, Kind: domain.DocDesign, Title: "Design", Body: "# Design\n\nSimple.",
	})
	s.ok(err)
	_, err = app.CreateDocument(ctx, service.DocumentInput{Kind: domain.DocReference, Title: "Glossary", Slug: "glossary"})
	s.ok(err)
	_, err = app.CreateDocument(ctx, service.DocumentInput{Kind: domain.DocReference, Title: "Again", Slug: "glossary"})
	s.is(err, store.ErrConflict)
	for _, in := range []service.DocumentInput{
		{Kind: domain.DocDesign}, {Title: "x"}, {Title: "x", Kind: "poem"},
	} {
		_, err = app.CreateDocument(ctx, in)
		s.is(err, domain.ErrInvalid)
	}
	_, err = app.CreateDocument(ctx, service.DocumentInput{InitiativeID: 99, Kind: domain.DocDesign, Title: "x"})
	s.is(err, store.ErrNotFound)

	_, err = app.GetDocument(ctx, 1)
	s.ok(err)
	_, err = app.GetDocument(ctx, 99)
	s.is(err, store.ErrNotFound)
	for _, f := range []service.DocumentFilter{
		{}, {InitiativeID: 1}, {ProjectOnly: true}, {Kind: domain.DocDesign}, {Kind: "poem"},
	} {
		_, err = app.ListDocuments(ctx, f)
		if f.Kind == "poem" {
			s.is(err, domain.ErrInvalid)
			continue
		}
		s.ok(err)
	}
	_, err = app.ListDocuments(ctx, service.DocumentFilter{InitiativeID: 1, ProjectOnly: true})
	s.is(err, domain.ErrInvalid)

	_, err = app.UpdateDocument(ctx, 1, service.DocumentPatch{
		Kind: ptr(domain.DocDecision), Title: ptr("Decided"), Body: ptr(""),
	})
	s.ok(err)
	_, err = app.UpdateDocument(ctx, 1, service.DocumentPatch{Title: ptr("")})
	s.is(err, domain.ErrInvalid)

	_, err = app.PromoteDocument(ctx, 1, "glossary")
	s.is(err, store.ErrConflict)
	_, err = app.PromoteDocument(ctx, 1, "")
	s.ok(err)
	_, err = app.ReturnDocument(ctx, 1, "")
	s.ok(err)
	_, err = app.PromoteDocument(ctx, 1, "decided")
	s.ok(err)
	_, err = app.ReturnDocument(ctx, 1, "decision")
	s.ok(err)
	_, err = app.ReturnDocument(ctx, 2, "")
	s.is(err, domain.ErrInvalid)

	_, err = app.ArchiveDocument(ctx, 2)
	s.ok(err)
	_, err = app.UpdateDocument(ctx, 2, service.DocumentPatch{Body: ptr("x")})
	s.is(err, service.ErrArchived)
	_, err = app.ListDocuments(ctx, service.DocumentFilter{IncludeArchived: true})
	s.ok(err)
	_, err = app.UnarchiveDocument(ctx, 2)
	s.ok(err)
	_, err = app.ArchiveDocument(ctx, 99)
	s.is(err, store.ErrNotFound)

	_, err = app.PreviewDelete(ctx, domain.KindDocument, 2, false)
	s.ok(err)
	_, err = app.DeleteDocument(ctx, 2)
	s.ok(err)
	_, err = app.DeleteDocument(ctx, 2)
	s.is(err, store.ErrNotFound)
}

func testSearch(s scenario) {
	app, ctx := s.a.app, s.ctx()
	s.plan()
	_, err := app.CreateDocument(ctx, service.DocumentInput{Kind: domain.DocReference, Title: "Basket rules", Body: "A basket holds things."})
	s.ok(err)

	found, err := app.Search(ctx, service.SearchInput{Query: "basket"})
	s.ok(err)
	s.check(len(found.Hits) > 0, "nothing found: %+v", found)
	_, err = app.Search(ctx, service.SearchInput{
		Query: "basket", Kinds: []domain.Kind{domain.KindTask, domain.KindDocument}, Limit: 1, IncludeArchived: true,
	})
	s.ok(err)
	_, err = app.Search(ctx, service.SearchInput{Query: "basket", InitiativeID: 1, Limit: -1})
	s.ok(err)
	_, err = app.Search(ctx, service.SearchInput{Query: "nothingofthekind"})
	s.ok(err)
	for _, in := range []service.SearchInput{
		{}, {Query: " "}, {Query: "x", Kinds: []domain.Kind{domain.KindNote}}, {Query: "x", Kinds: []domain.Kind{"poem"}},
	} {
		_, err = app.Search(ctx, in)
		s.is(err, domain.ErrInvalid)
	}
	_, err = app.Search(ctx, service.SearchInput{Query: "x", InitiativeID: 99})
	s.is(err, store.ErrNotFound)
}

func testVectorSearch(s scenario) {
	app, ctx := s.a.app, s.ctx()
	s.plan()
	embedder := embedfake.New()
	s.w.factory.Index().Embedder = embedder

	_, err := app.Search(ctx, service.SearchInput{Query: "basket"})
	s.is(err, search.ErrNotIndexed)
	s.check(!errors.Is(err, embed.ErrUnavailable), "not indexed is not unavailable: %v", err)

	svc := s.w.service(s.w.alpha)
	_, err = svc.Reindex(ctx, false, nil)
	s.ok(err)
	found, err := app.Search(ctx, service.SearchInput{Query: "basket"})
	s.ok(err)
	s.check(len(found.Hits) > 0 && found.Mode == search.ModeVector, "found %+v", found)

	embedder.FailWith(errors.New("no model"))
	_, err = app.Search(ctx, service.SearchInput{Query: "basket"})
	s.is(err, embed.ErrUnavailable)
}
