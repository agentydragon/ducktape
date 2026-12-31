package state

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/github_observer/storagepb"
	"google.golang.org/protobuf/proto"
)

func (p Projection) Encode() ([]byte, error) {
	work := &storagepb.Projection{HeadSha: p.HeadSHA}
	if v := p.Repository; v != nil {
		work.Repository = &storagepb.Repository{Id: v.ID, Name: v.Name}
	}
	for _, s := range p.Subjects {
		work.Subjects = append(work.Subjects, &storagepb.Subject{RepositoryId: s.RepositoryID, Kind: s.Kind, Key: s.Key})
	}
	if p.CheckRun != nil {
		work.CheckRun = storagecodec.CheckRun(*p.CheckRun)
	}
	if p.CommitStatus != nil {
		work.CommitStatus = storagecodec.CommitStatus(*p.CommitStatus)
	}
	if p.Review != nil {
		work.Review = storagecodec.Review(p.Review.PullRequestNumber, p.Review.Review)
	}
	if p.Lifecycle != nil {
		work.Lifecycle = storagecodec.Lifecycle(*p.Lifecycle)
	}
	return proto.Marshal(work)
}

func parsedTime(value *string) (*time.Time, error) {
	if value == nil {
		return nil, nil
	}
	at, err := time.Parse(time.RFC3339Nano, *value)
	return &at, err
}

func (p *Projection) decode(wire []byte) error {
	var work storagepb.Projection
	if err := proto.Unmarshal(wire, &work); err != nil {
		return err
	}
	p.HeadSHA = work.HeadSha
	if v := work.Repository; v != nil {
		p.Repository = &observation.Repository{ID: v.Id, Name: v.Name}
	}
	for _, s := range work.Subjects {
		p.Subjects = append(p.Subjects, SubjectKey{RepositoryID: s.RepositoryId, Kind: s.Kind, Key: s.Key})
	}
	if v := work.CheckRun; v != nil {
		started, err := parsedTime(v.StartedAt)
		if err != nil {
			return err
		}
		completed, err := parsedTime(v.CompletedAt)
		if err != nil {
			return err
		}
		p.CheckRun = &observation.CheckRun{
			RepositoryID: v.GetRepositoryId(), HeadSHA: v.GetHeadSha(), ID: v.GetId(), AppID: v.GetAppId(),
			Name: v.GetName(), Status: observation.CheckRunStatus(v.GetStatus()), Conclusion: v.Conclusion, DetailsURL: v.GetDetailsUrl(),
			StartedAt: started, CompletedAt: completed,
		}
	}
	if v := work.CommitStatus; v != nil {
		updated, err := parsedTime(v.UpdatedAt)
		if err != nil {
			return err
		}
		p.CommitStatus = &observation.CommitStatus{RepositoryID: v.GetRepositoryId(), SHA: v.GetSha(), ID: v.GetId(), Context: v.GetContext(), State: observation.CommitStatusState(v.GetState()), TargetURL: v.GetTargetUrl(), Description: v.Description, UpdatedAt: updated}
	}
	if v := work.Review; v != nil {
		submitted, err := parsedTime(v.SubmittedAt)
		if err != nil {
			return err
		}
		p.Review = &PRReviewObservation{PullRequestNumber: v.GetPullRequestNumber(), Review: observation.Review{
			ID: v.GetId(), Reviewer: observation.Reviewer{ID: v.Reviewer.GetId(), Login: v.Reviewer.GetLogin()},
			State: observation.ReviewState(v.GetState()), CommitSHA: v.GetCommitSha(), SubmittedAt: submitted, Body: v.GetBody(), HTMLURL: v.GetHtmlUrl(), Action: v.Action,
		}}
	}
	if v := work.Lifecycle; v != nil {
		p.Lifecycle = &observation.PRLifecycle{PullRequestNumber: v.GetPullRequestNumber(), State: observation.PullRequestState(v.GetState()), HeadSHA: v.GetHeadSha(), BaseRef: v.GetBaseRef(), Action: v.Action}
	}
	return nil
}
